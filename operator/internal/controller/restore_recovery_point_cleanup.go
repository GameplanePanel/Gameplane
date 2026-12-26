package controller

import (
	"context"
	"fmt"
	"strconv"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/recorder"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Recovery points are removed after KeepDays (Helm
// backups.preRestoreRecoveryPoint.keepDays, default 7; 0 keeps them).
//
// The record that drives the removal is a suspended Job, created when the
// recovery point succeeds: recovery-point-forget-<restore UID>, the same
// `restic forget <id> --prune` Pod a deleted Backup runs (buildForgetPodSpec).
// No Restore owns it, so deleting the Restore early does not lose it. The
// RecoveryPointCleanupReconciler unsuspends it once the recovery point is
// older than KeepDays, and deletes it after it succeeded. Deleting the
// suspended Job keeps the recovery point for good.
//
// forget --prune waits at most 10 minutes for the repository lock, so a long
// backup or restore on the same repository, or a short network fault, can fail
// it. A failed forget Job is replaced by a suspended copy,
// recovery-point-forget-<restore UID>-<attempt>, that waits 1h, 2h, 4h ... (at
// most 24h) before it runs, with a Warning event each time. After
// recoveryPointCleanupMaxAttempts failures the failed Job stays, with a
// Warning event, and the snapshot stays in the repository.
//
// A suspended Job creates no Pod. Anyone who could forge one can already
// create Jobs that mount the repository Secret, so the record grants nothing.

const (
	// recoveryPointCleanupLabel marks the suspended forget Job of a recovery point.
	recoveryPointCleanupLabel = "restore.gameplane.local/recovery-point-cleanup"
	// recoveryPointTakenAtAnnotation is when the recovery point finished (RFC 3339, UTC).
	recoveryPointTakenAtAnnotation = "restore.gameplane.local/recovery-point-taken-at"
	// recoveryPointRestoreNameAnnotation and recoveryPointRestoreUIDAnnotation
	// name the Restore that took the recovery point.
	recoveryPointRestoreNameAnnotation = "restore.gameplane.local/restore-name"
	recoveryPointRestoreUIDAnnotation  = "restore.gameplane.local/restore-uid"
	// recoveryPointCleanupAttemptAnnotation counts forget attempts (absent = 1).
	recoveryPointCleanupAttemptAnnotation = "restore.gameplane.local/recovery-point-cleanup-attempt"
	// recoveryPointCleanupRetryAfterAnnotation is the earliest time (RFC 3339,
	// UTC) a retried forget Job may run.
	recoveryPointCleanupRetryAfterAnnotation = "restore.gameplane.local/recovery-point-cleanup-retry-after"
	// recoveryPointCleanupBusyPoll is how often an expired recovery point whose
	// Restore still runs is checked again.
	recoveryPointCleanupBusyPoll = 10 * time.Minute
	// recoveryPointCleanupMaxAttempts bounds the forget attempts of one
	// recovery point: about 3.3 days of retries with the delays below. A
	// single digit keeps the retry Job name at most 60 characters.
	recoveryPointCleanupMaxAttempts = 8
	// recoveryPointCleanupFirstRetryDelay doubles after each failure, up to
	// recoveryPointCleanupMaxRetryDelay.
	recoveryPointCleanupFirstRetryDelay = time.Hour
	recoveryPointCleanupMaxRetryDelay   = 24 * time.Hour
)

const (
	// DefaultPreRestoreRecoveryPointKeepDays is the default of
	// --backup-pre-restore-recovery-point-keep-days.
	DefaultPreRestoreRecoveryPointKeepDays = 7
	// MaxPreRestoreRecoveryPointKeepDays bounds that flag (ten years).
	MaxPreRestoreRecoveryPointKeepDays = 3650
)

// jobSelectorTemplateLabels are the Pod template labels the Job API adds from
// a Job's own UID and name. A copy of a template must drop them, or the API
// rejects the new Job because they do not match its generated selector.
var jobSelectorTemplateLabels = []string{
	"controller-uid", "job-name",
	"batch.kubernetes.io/controller-uid", "batch.kubernetes.io/job-name",
}

// recoveryPointCleanupJobName is keyed by the Restore UID, so a Restore
// recreated under the same name never collides with a pending cleanup. It is
// at most 58 characters, inside the 63-character job-name label limit.
func recoveryPointCleanupJobName(rs *gameplanev1alpha1.Restore) string {
	return recoveryPointCleanupJobNameFor(string(rs.UID), 1)
}

// recoveryPointCleanupJobNameFor names the forget Job of one attempt: the
// first has no suffix, later ones end in -<attempt> (at most 60 characters).
func recoveryPointCleanupJobNameFor(restoreUID string, attempt int) string {
	name := "recovery-point-forget-" + restoreUID
	if attempt > 1 {
		name += "-" + strconv.Itoa(attempt)
	}
	return name
}

// isRecoveryPointCleanupFor reports whether job is a recovery point cleanup
// record of the Restore with UID restoreUID. A Job that merely has the same
// name (for example the recovery-point Job of a Restore named forget-<uid>)
// is not.
func isRecoveryPointCleanupFor(job *batchv1.Job, restoreUID string) bool {
	return job.Labels[recoveryPointCleanupLabel] == "true" &&
		job.Annotations[recoveryPointRestoreUIDAnnotation] == restoreUID
}

// A legacy cleanup has neither an approval nor an identity requirement.
// Pinned Jobs must keep both the reviewed name and UID across retries.
func matchingPointApproval(job *batchv1.Job, name string, approval map[string]string) bool {
	want, pinned := approval[accessDestinationUID]
	got, present := job.Annotations[accessDestinationUID]
	return pinned == present && (!pinned || want != "" && got == want && name != "" && job.Annotations[recoveryPointRepoAnnotation] == name)
}

// ensureRecoveryPointCleanupJob creates the suspended forget Job for the
// recovery point id in repository repo. It exists already on a retry; a Job of
// that name that is not this Restore's record is an error, so the Restore
// waits (nothing written) instead of trusting it.
func (r *RestoreReconciler) ensureRecoveryPointCleanupJob(
	ctx context.Context, rs *gameplanev1alpha1.Restore, id, repo string, approval map[string]string, takenAt time.Time,
) error {
	forget := &BackupReconciler{ResticImage: r.ResticImage, BackupResources: r.BackupResources}
	podSpec := forget.buildForgetPodSpec(&gameplanev1alpha1.Backup{
		Spec:   gameplanev1alpha1.BackupSpec{RepoRef: &gameplanev1alpha1.SecretKeySelector{Name: repo}},
		Status: gameplanev1alpha1.BackupStatus{SnapshotID: id},
	})
	if err := applyRepoAccess(ctx, r.apiReader(), rs.Namespace, repo, approval, &podSpec, r.AgentImage, r.AgentImagePullPolicy); err != nil {
		return err
	}
	backoff := forgetJobBackoffLimit
	deadline := forgetJobDeadlineSeconds
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      recoveryPointCleanupJobName(rs),
			Namespace: rs.Namespace,
			Labels:    map[string]string{recoveryPointCleanupLabel: "true"},
			Annotations: map[string]string{
				recoveryPointTakenAtAnnotation:     takenAt.UTC().Format(time.RFC3339),
				recoveryPointRestoreNameAnnotation: rs.Name,
				recoveryPointRestoreUIDAnnotation:  string(rs.UID),
			},
		},
		// Deliberately no owner reference: the recovery point outlives its Restore.
		Spec: batchv1.JobSpec{
			Suspend:               ptrTo(true),
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
					// The chart's backup egress policy selects this label.
					backupRestoreJobLabel:     backupRestoreJobValue,
					recoveryPointCleanupLabel: "true",
				}},
				Spec: podSpec,
			},
		},
	}
	if uid, pinned := approval[accessDestinationUID]; pinned {
		job.Annotations[accessDestinationUID] = uid
		job.Annotations[recoveryPointRepoAnnotation] = repo
	}
	err := r.Create(ctx, job)
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create recovery point cleanup job %s: %w", job.Name, err)
	}
	var existing batchv1.Job
	if err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(job), &existing); err != nil {
		return fmt.Errorf("get recovery point cleanup job %s: %w", job.Name, err)
	}
	if !isRecoveryPointCleanupFor(&existing, string(rs.UID)) || !matchingPointApproval(&existing, repo, approval) {
		return fmt.Errorf("job %s exists but is not the recovery point cleanup of restore %s; the restore waits until that name is free", job.Name, rs.Name)
	}
	return nil
}

// RecoveryPointCleanupReconciler starts the suspended forget Job of a recovery
// point once it is older than KeepDays, retries a failed one, and removes the
// Job after it succeeded.
type RecoveryPointCleanupReconciler struct {
	client.Client
	APIReader client.Reader
	// KeepDays is how many days a recovery point is kept; 0 keeps them all.
	KeepDays int
	// EventRecorder reports failed and abandoned forgets on the Job; nil (unit
	// tests) records nothing.
	EventRecorder recorder.EventRecorder
}

func (r *RecoveryPointCleanupReconciler) reader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// Job writes are granted by the namespace Roles (role_namespace.yaml and the
// chart), like every other Job the operator creates; events are granted
// cluster-wide (see the BackupReconciler markers).
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch
// +kubebuilder:rbac:groups=gameplane.local,resources=restores,verbs=get;list;watch

func (r *RecoveryPointCleanupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var job batchv1.Job
	if err := r.reader().Get(ctx, req.NamespacedName, &job); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if job.Labels[recoveryPointCleanupLabel] != "true" || !job.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	if job.Status.Succeeded > 0 {
		// The recovery point is forgotten; the record has done its work.
		if err := r.Delete(ctx, &job, client.Preconditions{UID: &job.UID, ResourceVersion: &job.ResourceVersion}, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil &&
			!apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("delete recovery point cleanup job %s: %w", job.Name, err)
		}
		return ctrl.Result{}, nil
	}
	if jobPermanentlyFailed(&job) {
		return ctrl.Result{}, r.retryFailedCleanup(ctx, &job)
	}
	if job.Spec.Suspend == nil || !*job.Spec.Suspend {
		// Started: the Job controller owns it until it succeeds or fails.
		return ctrl.Result{}, nil
	}
	now := time.Now()
	wait, expires := recoveryPointCleanupWait(&job, r.KeepDays, now)
	if !expires {
		return ctrl.Result{}, nil
	}
	if retry := recoveryPointCleanupRetryWait(&job, now); retry > wait {
		wait = retry
	}
	if wait > 0 {
		return ctrl.Result{RequeueAfter: wait}, nil
	}
	running, err := r.restoreStillRunning(ctx, &job)
	if err != nil {
		return ctrl.Result{}, err
	}
	if running {
		// forget --prune locks the repository; never run it under the restore.
		return ctrl.Result{RequeueAfter: recoveryPointCleanupBusyPoll}, nil
	}
	// This worker can start days after it was created. Never run forget
	// against a same-name replacement or an unapproved destination.
	if _, pinned := job.Annotations[accessDestinationUID]; pinned {
		ref := &gameplanev1alpha1.SecretKeySelector{Name: job.Annotations[recoveryPointRepoAnnotation]}
		ok, err := readApprovedDestination(ctx, r.reader(), job.Namespace, ref, job.Annotations)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !ok {
			r.recordEvent(&job, corev1.EventTypeWarning, "DestinationUnavailable", "Recovery point cleanup remains suspended because its approved repository is unavailable")
			return ctrl.Result{RequeueAfter: recoveryPointCleanupBusyPoll}, nil
		}
	}
	patch := client.MergeFromWithOptions(job.DeepCopy(), client.MergeFromWithOptimisticLock{})
	job.Spec.Suspend = ptrTo(false)
	if err := r.Patch(ctx, &job, patch); err != nil {
		return ctrl.Result{}, fmt.Errorf("start recovery point cleanup job %s: %w", job.Name, err)
	}
	return ctrl.Result{}, nil
}

// retryFailedCleanup replaces a failed forget Job by a suspended copy of it
// that may run once its retry-after time has passed. The copy is created
// before the failed Job is deleted, so a crash in between leaves two records
// (the second forget finds the snapshot gone, which counts as success), never
// none. After recoveryPointCleanupMaxAttempts the failed Job is kept.
func (r *RecoveryPointCleanupReconciler) retryFailedCleanup(ctx context.Context, job *batchv1.Job) error {
	restoreUID := job.Annotations[recoveryPointRestoreUIDAnnotation]
	attempt := recoveryPointCleanupAttempt(job)
	if restoreUID == "" || attempt >= recoveryPointCleanupMaxAttempts {
		r.recordEvent(job, corev1.EventTypeWarning, "RecoveryPointCleanupGaveUp", fmt.Sprintf(
			"forgetting the recovery point failed %d times and is not retried; the snapshot stays in the repository. Check the repository, then forget the snapshot with restic and delete this Job",
			attempt))
		return nil
	}
	next := attempt + 1
	delay := recoveryPointCleanupRetryDelay(attempt)
	template := job.Spec.Template.DeepCopy()
	for _, key := range jobSelectorTemplateLabels {
		delete(template.Labels, key)
	}
	retry := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      recoveryPointCleanupJobNameFor(restoreUID, next),
			Namespace: job.Namespace,
			Labels:    map[string]string{recoveryPointCleanupLabel: "true"},
			Annotations: map[string]string{
				recoveryPointTakenAtAnnotation:           job.Annotations[recoveryPointTakenAtAnnotation],
				recoveryPointRestoreNameAnnotation:       job.Annotations[recoveryPointRestoreNameAnnotation],
				recoveryPointRestoreUIDAnnotation:        restoreUID,
				recoveryPointCleanupAttemptAnnotation:    strconv.Itoa(next),
				recoveryPointCleanupRetryAfterAnnotation: time.Now().Add(delay).UTC().Format(time.RFC3339),
			},
		},
		Spec: batchv1.JobSpec{
			Suspend:               ptrTo(true),
			BackoffLimit:          job.Spec.BackoffLimit,
			ActiveDeadlineSeconds: job.Spec.ActiveDeadlineSeconds,
			Template:              *template,
		},
	}
	if uid, pinned := job.Annotations[accessDestinationUID]; pinned {
		retry.Annotations[accessDestinationUID] = uid
		retry.Annotations[recoveryPointRepoAnnotation] = job.Annotations[recoveryPointRepoAnnotation]
	}
	if err := r.Create(ctx, retry); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create retry %s of recovery point cleanup job %s: %w", retry.Name, job.Name, err)
		}
		var existing batchv1.Job
		if err := r.reader().Get(ctx, client.ObjectKeyFromObject(retry), &existing); err != nil {
			return fmt.Errorf("get recovery point cleanup job %s: %w", retry.Name, err)
		}
		if !isRecoveryPointCleanupFor(&existing, restoreUID) || !matchingPointApproval(&existing, job.Annotations[recoveryPointRepoAnnotation], job.Annotations) {
			return fmt.Errorf("job %s exists but is not a recovery point cleanup of restore UID %s", retry.Name, restoreUID)
		}
	} else {
		r.recordEvent(retry, corev1.EventTypeWarning, "RecoveryPointCleanupFailed", fmt.Sprintf(
			"forgetting the recovery point failed (Job %s, attempt %d of %d); this Job tries again after %s",
			job.Name, attempt, recoveryPointCleanupMaxAttempts, delay))
	}
	if err := r.Delete(ctx, job, client.Preconditions{UID: &job.UID, ResourceVersion: &job.ResourceVersion}, client.PropagationPolicy(metav1.DeletePropagationBackground)); err != nil &&
		!apierrors.IsNotFound(err) {
		return fmt.Errorf("delete failed recovery point cleanup job %s: %w", job.Name, err)
	}
	return nil
}

func (r *RecoveryPointCleanupReconciler) recordEvent(job *batchv1.Job, eventType, reason, message string) {
	if r.EventRecorder == nil {
		return
	}
	r.EventRecorder.Eventf(job, nil, eventType, reason, reason, "%s", message)
}

// recoveryPointCleanupWait returns how long the recovery point behind job is
// still kept. expires is false when it is kept for good: keepDays is 0, or the
// taken-at annotation is missing or unreadable (data is never removed on a
// guess).
func recoveryPointCleanupWait(job *batchv1.Job, keepDays int, now time.Time) (wait time.Duration, expires bool) {
	if keepDays <= 0 {
		return 0, false
	}
	takenAt, err := time.Parse(time.RFC3339, job.Annotations[recoveryPointTakenAtAnnotation])
	if err != nil {
		return 0, false
	}
	return takenAt.Add(time.Duration(keepDays) * 24 * time.Hour).Sub(now), true
}

// recoveryPointCleanupRetryWait returns how long a retried forget Job must
// still wait; 0 when it has no (readable) retry-after time.
func recoveryPointCleanupRetryWait(job *batchv1.Job, now time.Time) time.Duration {
	after, err := time.Parse(time.RFC3339, job.Annotations[recoveryPointCleanupRetryAfterAnnotation])
	if err != nil {
		return 0
	}
	return after.Sub(now)
}

// recoveryPointCleanupAttempt is the attempt number of job: 1 for the first
// record, which carries no attempt annotation.
func recoveryPointCleanupAttempt(job *batchv1.Job) int {
	attempt, err := strconv.Atoi(job.Annotations[recoveryPointCleanupAttemptAnnotation])
	if err != nil || attempt < 1 {
		return 1
	}
	return attempt
}

// recoveryPointCleanupRetryDelay is the wait after the given failed attempt:
// 1h, 2h, 4h, 8h, 16h, then 24h.
func recoveryPointCleanupRetryDelay(failedAttempt int) time.Duration {
	delay := recoveryPointCleanupFirstRetryDelay
	for i := 1; i < failedAttempt && delay < recoveryPointCleanupMaxRetryDelay; i++ {
		delay *= 2
	}
	return min(delay, recoveryPointCleanupMaxRetryDelay)
}

// restoreStillRunning reports whether the Restore that took the recovery
// point still exists under the same UID and has not finished.
func (r *RecoveryPointCleanupReconciler) restoreStillRunning(ctx context.Context, job *batchv1.Job) (bool, error) {
	name := job.Annotations[recoveryPointRestoreNameAnnotation]
	if name == "" {
		return false, nil
	}
	var rs gameplanev1alpha1.Restore
	if err := r.reader().Get(ctx, types.NamespacedName{Namespace: job.Namespace, Name: name}, &rs); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("get restore %s for recovery point cleanup: %w", name, err)
	}
	if string(rs.UID) != job.Annotations[recoveryPointRestoreUIDAnnotation] {
		return false, nil
	}
	return rs.Status.Phase != gameplanev1alpha1.RestorePhaseSucceeded &&
		rs.Status.Phase != gameplanev1alpha1.RestorePhaseFailed, nil
}

func (r *RecoveryPointCleanupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.APIReader == nil {
		r.APIReader = mgr.GetAPIReader()
	}
	return ctrl.NewControllerManagedBy(mgr).
		Named("recoverypointcleanup").
		For(&batchv1.Job{}, builder.WithPredicates(predicate.NewPredicateFuncs(func(o client.Object) bool {
			return o.GetLabels()[recoveryPointCleanupLabel] == "true"
		}))).
		Complete(r)
}
