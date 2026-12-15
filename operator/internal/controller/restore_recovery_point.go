package controller

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Before a restore writes to a live server's volumes, the operator takes a
// restic snapshot of the data that is there now (the recovery point), waits
// for it to succeed and records its ID in status.preRestoreSnapshot. The
// restore Job, or the upload copy Pod, is created only after that. A failed
// recovery point fails the Restore before anything is written.
//
// It runs only when RestoreReconciler.PreRestoreRecoveryPoint is set (Helm
// backups.preRestoreRecoveryPoint.enabled, default true):
//   - panel Restic restores require the admitted target repository. GitOps
//     restores without panel pins retain the source repository behavior.
//   - upload restores (spec 041) store it in the server's own backup
//     repository (spec.backupPolicy.repoRef) when that Secret is complete,
//     else in the namespace's backup destination, and run without one when
//     there is neither;
//   - CSI restores never overwrite an existing server and take none.
//
// A Restore that is already Running when the operator is upgraded never
// enters this step: it runs in the Suspending phase, before Running.
//
// Each recovery point also gets a suspended forget Job that no Restore owns
// (restore_recovery_point_cleanup.go), so it is removed after the configured
// number of days even when its Restore was deleted earlier. The forget Job is
// created when the operator sees the recovery point succeed: a Restore deleted
// while its recovery point still runs leaves any snapshot restic already wrote
// without one (find it with restic snapshots --tag restore-uid-<uid>).

const (
	// Keep source reads and the target's pre-restore writes independent.
	sourceDestinationUID = "restore.gameplane.local/source-destination-uid"
	pointDestinationName = "gameplane.local/access-recovery-point-name"
	pointDestinationUID  = "gameplane.local/access-recovery-point-uid"

	// restoreRecoveryPointLabel marks the pods of a recovery-point Job.
	restoreRecoveryPointLabel = "restore.gameplane.local/recovery-point"
	// recoveryPointRepoAnnotation on the recovery-point Job names the
	// repository Secret it writes to, so the recorded status never depends on
	// a later lookup of the source Backup, the server's backup policy or the
	// destination list.
	recoveryPointRepoAnnotation = "restore.gameplane.local/recovery-point-repo"
	// recoveryPointTag is the restic tag on every pre-restore snapshot, so an
	// administrator can list or forget them: `restic snapshots --tag gameplane-pre-restore`.
	recoveryPointTag = "gameplane-pre-restore"
	// recoveryPointContainer is the container whose termination message carries
	// the snapshot ID.
	recoveryPointContainer = "restic"
	// recoveryPointCondition reports on the Restore whether a recovery point was taken.
	recoveryPointCondition = "RecoveryPoint"
)

// preRestoreSnapshotIDPattern is the shape of a restic snapshot ID, the same
// check the forget Job applies before it trusts an ID.
var preRestoreSnapshotIDPattern = regexp.MustCompile(`^[0-9a-f]{8,64}$`)

// recoveryPointScript runs `restic backup` (arguments follow as "$@") and
// writes the snapshot ID of its JSON summary line to the termination log, so
// the operator reads the ID from the Pod status without a log client. Values
// reach the script only as arguments, never as interpolated shell text.
const recoveryPointScript = `set -eu
restic "$@" > /tmp/backup.json
id=$(grep '"message_type":"summary"' /tmp/backup.json | tail -n 1 | sed 's/.*"snapshot_id":"\([0-9a-f]*\)".*/\1/')
test -n "$id"
printf '%s' "$id" > /dev/termination-log
`

// recoveryPointSource is what a recovery point captures and where it goes.
type recoveryPointSource struct {
	// RepoSecretName is the repository Secret. Empty means the target has no
	// usable repository: no recovery point is taken and SkipMessage says why.
	RepoSecretName string
	// Approval carries the destination UID through the worker and cleanup.
	Approval map[string]string
	// Volumes are the all-data roots to capture. Nil captures the primary
	// data claim at /data, the legacy layout.
	Volumes []gameplanev1alpha1.BackupVolumeCoverage
	// SkipReason and SkipMessage fill the RecoveryPoint=False condition when
	// RepoSecretName is empty.
	SkipReason  string
	SkipMessage string
}

func restoreRecoveryPointJobName(rs *gameplanev1alpha1.Restore) string {
	return "recovery-point-" + rs.Name
}

// Preserve the data about to be overwritten, including all pinned v2 roots.
// Only non-panel Restores may use the historical source repository default.
func (r *RestoreReconciler) resticRecoveryPointSource(ctx context.Context, rs *gameplanev1alpha1.Restore, src *gameplanev1alpha1.Backup, gs *gameplanev1alpha1.GameServer) (recoveryPointSource, error) {
	want := recoveryPointSource{SkipReason: "NoRepository", SkipMessage: "source backup has no restic repository"}
	if rs.Status.RecoveryPlan != nil {
		want.Volumes = rs.Status.RecoveryPlan.Volumes
	}
	_, scoped := rs.Annotations[accessSourceServerUID]
	_, bound := rs.Annotations[accessBackupUID]
	if !scoped && !bound {
		if src.Spec.RepoRef != nil {
			want.RepoSecretName = src.Spec.RepoRef.Name
		}
		if uid, pinned := src.Annotations[accessDestinationUID]; pinned {
			want.Approval = map[string]string{accessDestinationUID: uid}
		}
		return want, nil
	}
	name, uid := rs.Annotations[pointDestinationName], rs.Annotations[pointDestinationUID]
	if name == "" || uid == "" || rs.Annotations[accessServerUID] == "" || !matchesAccessPin(rs.Annotations, accessServerUID, gs) {
		return want, fmt.Errorf("target has no approved recovery point destination: %w", errRefNotOwned)
	}
	policy := gs.Spec.BackupPolicy
	pin, pinned := gs.Annotations[accessDestinationUID]
	if policy != nil && policy.RepoRef.Name != name || pinned && (policy == nil || pin != uid) {
		return want, fmt.Errorf("target backup policy changed after review: %w", errRefNotOwned)
	}
	want.RepoSecretName = name
	want.Approval = map[string]string{accessDestinationUID: uid}
	ok, err := readApprovedDestination(ctx, r.apiReader(), rs.Namespace, &gameplanev1alpha1.SecretKeySelector{Name: name}, want.Approval)
	if err != nil {
		return want, err
	}
	if !ok {
		return want, fmt.Errorf("target recovery point destination is no longer available: %w", errRefNotOwned)
	}
	return want, nil
}

// uploadRecoveryPointSource captures every target volume of an upload restore.
// It writes to the server's own backup repository (spec.backupPolicy.repoRef)
// when that Secret exists with both repo and password, and otherwise to the
// namespace's backup destination. With neither it returns an empty
// RepoSecretName and the upload runs as before.
func (r *RestoreReconciler) uploadRecoveryPointSource(
	ctx context.Context, namespace string, gs *gameplanev1alpha1.GameServer, volumes []uploadVolume,
) (recoveryPointSource, error) {
	repo, ownIncomplete, err := r.ownBackupRepo(ctx, namespace, gs)
	if err != nil {
		return recoveryPointSource{}, err
	}
	var incomplete []string
	if repo == "" {
		repo, incomplete, err = r.backupDestinationRepo(ctx, namespace)
		if err != nil {
			return recoveryPointSource{}, err
		}
	}
	if repo == "" {
		return recoveryPointSource{SkipReason: "NoBackupDestination", SkipMessage: uploadSkipMessage(ownIncomplete, incomplete)}, nil
	}
	coverage := make([]gameplanev1alpha1.BackupVolumeCoverage, 0, len(volumes))
	for _, v := range volumes {
		coverage = append(coverage, gameplanev1alpha1.BackupVolumeCoverage{
			LogicalName:    v.LogicalName,
			SnapshotRoot:   "/volumes/" + v.LogicalName,
			ClaimName:      v.ClaimName,
			Included:       true,
			Classification: "data",
		})
	}
	want := recoveryPointSource{RepoSecretName: repo, Volumes: coverage}
	if gs != nil {
		if uid, pinned := gs.Annotations[accessDestinationUID]; pinned {
			want.Approval = map[string]string{accessDestinationUID: uid}
		}
	}
	return want, nil
}

// uploadSkipMessage explains why an upload restore runs without a recovery
// point. A Secret without repo or password (for example a destination saved
// under the old url key) cannot be used by any restic Job; it is named rather
// than skipped silently. Saving it again in the dashboard fixes a destination.
func uploadSkipMessage(ownIncomplete string, incomplete []string) string {
	var reasons []string
	if ownIncomplete != "" {
		reasons = append(reasons, fmt.Sprintf("the server's backup repository %s lacks the repo or password key", ownIncomplete))
	}
	if len(incomplete) > 0 {
		reasons = append(reasons, fmt.Sprintf("backup destination %s lacks the repo or password key (save it again in the dashboard)",
			strings.Join(incomplete, ", ")))
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "no backup destination in this namespace")
	}
	return strings.Join(reasons, "; ") + ", so the upload restore runs without a recovery point"
}

// ownBackupRepo returns the Secret named by the server's
// spec.backupPolicy.repoRef when it exists and holds both repo and password.
// It returns "" when the server has no backup policy or the Secret is missing;
// when the Secret exists but lacks a key, ownIncomplete names it.
func (r *RestoreReconciler) ownBackupRepo(
	ctx context.Context, namespace string, gs *gameplanev1alpha1.GameServer,
) (string, string, error) {
	if gs == nil {
		return "", "", nil
	}
	if _, pinned := gs.Annotations[accessDestinationUID]; pinned {
		if gs.Spec.BackupPolicy == nil {
			return "", "", fmt.Errorf("missing target backup policy: %w", errRefNotOwned)
		}
		ok, err := readApprovedDestination(ctx, r.apiReader(), namespace, &gs.Spec.BackupPolicy.RepoRef, gs.Annotations)
		if err != nil {
			return "", "", err
		}
		if !ok {
			return "", "", fmt.Errorf("target backup repository approval changed: %w", errRefNotOwned)
		}
		return gs.Spec.BackupPolicy.RepoRef.Name, "", nil
	}
	if gs.Spec.BackupPolicy == nil || gs.Spec.BackupPolicy.RepoRef.Name == "" {
		return "", "", nil
	}
	name := gs.Spec.BackupPolicy.RepoRef.Name
	var secret corev1.Secret
	if err := r.apiReader().Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, &secret); err != nil {
		if apierrors.IsNotFound(err) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("get backup repository %s/%s: %w", namespace, name, err)
	}
	if secret.DeletionTimestamp != nil || len(missingRepoSecretKeys(&secret)) > 0 {
		return "", name, nil
	}
	return name, "", nil
}

// backupDestinationRepo returns the namespace's usable backup destination: the
// first, by name, Secret labelled gameplane.local/backup-destination=true that
// holds both repo and password. modpack backupFirst (modpackBackupRepo) uses
// the same label and order but does not skip incomplete Secrets. repo is ""
// with a nil error when there is none; incomplete then names the labelled
// Secrets that were skipped, sorted.
func (r *RestoreReconciler) backupDestinationRepo(ctx context.Context, namespace string) (string, []string, error) {
	var list corev1.SecretList
	if err := r.apiReader().List(ctx, &list, client.InNamespace(namespace),
		client.MatchingLabels{backupDestinationLabel: "true"}); err != nil {
		return "", nil, fmt.Errorf("list backup destinations in %s: %w", namespace, err)
	}
	var incomplete []string
	names := make([]string, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].DeletionTimestamp != nil {
			continue
		}
		if len(missingRepoSecretKeys(&list.Items[i])) == 0 {
			names = append(names, list.Items[i].Name)
		} else {
			incomplete = append(incomplete, list.Items[i].Name)
		}
	}
	if len(names) == 0 {
		sort.Strings(incomplete)
		return "", incomplete, nil
	}
	sort.Strings(names)
	return names[0], nil, nil
}

// restoreSourceOf copies from src what a restic Restore needs once its
// snapshot is pinned. It returns nil for a CSI source, whose snapshot is
// garbage-collected with the Backup, and for a source with no repository.
func restoreSourceOf(src *gameplanev1alpha1.Backup) *gameplanev1alpha1.RestoreSource {
	if src.Spec.Strategy == "volume-snapshot" || src.Spec.RepoRef == nil {
		return nil
	}
	return &gameplanev1alpha1.RestoreSource{
		BackupUID:       string(src.UID),
		RepoSecretName:  src.Spec.RepoRef.Name,
		VolumePolicy:    src.Spec.VolumePolicy,
		CaptureFormat:   src.Annotations[captureFormatAnnotation],
		CaptureManifest: src.Status.CaptureManifest.DeepCopy(),
	}
}

// restoreSourceFromStatus rebuilds, from status.source, the part of the source
// Backup a pinned restic restore reads. It returns nil when the Restore has no
// pinned copy (a CSI restore, or one pinned before status.source existed); the
// caller then reads the live Backup as before.
func restoreSourceFromStatus(rs *gameplanev1alpha1.Restore) *gameplanev1alpha1.Backup {
	s := rs.Status.Source
	if s == nil || rs.Spec.BackupRef == nil {
		return nil
	}
	src := &gameplanev1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: rs.Spec.BackupRef.Name, Namespace: rs.Namespace, UID: types.UID(s.BackupUID)},
		Spec: gameplanev1alpha1.BackupSpec{
			RepoRef:      &gameplanev1alpha1.SecretKeySelector{Name: s.RepoSecretName},
			Strategy:     "restic-snapshot",
			VolumePolicy: s.VolumePolicy,
		},
		Status: gameplanev1alpha1.BackupStatus{
			Phase:           gameplanev1alpha1.BackupPhaseSucceeded,
			SnapshotID:      rs.Status.SnapshotID,
			CaptureManifest: s.CaptureManifest.DeepCopy(),
		},
	}
	if s.CaptureFormat != "" {
		src.Annotations = map[string]string{captureFormatAnnotation: s.CaptureFormat}
	}
	if uid, pinned := rs.Annotations[sourceDestinationUID]; pinned {
		if src.Annotations == nil {
			src.Annotations = make(map[string]string)
		}
		src.Annotations[accessDestinationUID] = uid
	}
	return src
}

// withRecoveryPointNote adds the recovery point to a failure message, so the
// administrator knows where the data from before the restore is.
func withRecoveryPointNote(rs *gameplanev1alpha1.Restore, msg string) string {
	p := rs.Status.PreRestoreSnapshot
	if p == nil {
		return msg
	}
	return fmt.Sprintf("%s; recovery point: restic snapshot %s in the repository of Secret %q holds the data of server %q from before this restore",
		msg, p.SnapshotID, p.RepoSecretName, rs.Spec.ServerRef.Name)
}

// recoveryPointJobFailure reuses the restore Job's failure details (Job
// condition reasons, worker exit codes) for the recovery-point Job, without
// their "restore job" prefix, which would name the wrong Job.
func recoveryPointJobFailure(err error) string {
	return "recovery point Job reported Failed" + strings.TrimPrefix(err.Error(), "restore job reported Failed")
}

func (r *RestoreReconciler) failRecoveryPoint(ctx context.Context, rs *gameplanev1alpha1.Restore, msg string) (bool, ctrl.Result, error) {
	if rs.Spec.Upload != nil {
		res, err := r.failUpload(ctx, rs, msg)
		return false, res, err
	}
	res, err := r.fail(ctx, rs, msg)
	return false, res, err
}

// reconcileRecoveryPoint drives the recovery point of rs. The caller goes on
// in the same pass only when proceed is true: want names no repository (no
// recovery point is taken, the RecoveryPoint=False condition is set in memory
// and persisted by the caller's next status write). Otherwise the caller
// returns res and err; once status.preRestoreSnapshot is persisted the next
// pass skips this step. The target must already be fenced (Suspending phase,
// guard held); the Job mounts the data volumes read-only.
func (r *RestoreReconciler) reconcileRecoveryPoint(
	ctx context.Context, rs *gameplanev1alpha1.Restore, gs *gameplanev1alpha1.GameServer,
	tmpl *gameplanev1alpha1.GameTemplate, want recoveryPointSource,
) (bool, ctrl.Result, error) {
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: restoreRecoveryPointJobName(rs), Namespace: rs.Namespace}}
	err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(job), job)
	if apierrors.IsNotFound(err) {
		if want.RepoSecretName == "" {
			rs.Status.Conditions = upsertCondition(rs.Status.Conditions, metav1.Condition{
				Type:               recoveryPointCondition,
				Status:             metav1.ConditionFalse,
				Reason:             want.SkipReason,
				Message:            want.SkipMessage,
				ObservedGeneration: rs.Generation,
			})
			return true, ctrl.Result{}, nil
		}
		return r.createRecoveryPointJob(ctx, rs, gs, tmpl, want)
	}
	if err != nil {
		return false, ctrl.Result{}, err
	}
	if !metav1.IsControlledBy(job, rs) || job.Annotations[restoreTargetAnnotation] != rs.Annotations[restoreTargetAnnotation] {
		return r.failRecoveryPoint(ctx, rs, "recovery point Job does not belong to this Restore and target; no data was changed")
	}
	if !matchingPointApproval(job, want.RepoSecretName, want.Approval) {
		return r.failRecoveryPoint(ctx, rs, "recovery point Job has a different destination")
	}
	switch {
	case job.Status.Succeeded > 0:
		id, err := r.recoveryPointSnapshotID(ctx, job)
		if err != nil {
			return r.failRecoveryPoint(ctx, rs, fmt.Sprintf(
				"recovery point of server %q finished but its snapshot ID could not be read, so the restore did not start and no data was changed: %v",
				rs.Spec.ServerRef.Name, err))
		}
		repo := job.Annotations[recoveryPointRepoAnnotation]
		if repo == "" {
			return r.failRecoveryPoint(ctx, rs, "recovery point Job names no repository; no data was changed")
		}
		now := metav1.Now()
		// The cleanup Job is the durable record that removes the recovery
		// point later; it is created before the status write so a crash in
		// between cannot leave a recorded recovery point without one.
		if err := r.ensureRecoveryPointCleanupJob(ctx, rs, id, repo, want.Approval, now.Time); err != nil {
			return false, ctrl.Result{}, err
		}
		rs.Status.PreRestoreSnapshot = &gameplanev1alpha1.RestorePreRestoreSnapshot{
			SnapshotID:     id,
			RepoSecretName: repo,
			TakenAt:        &now,
		}
		rs.Status.Conditions = upsertCondition(rs.Status.Conditions, metav1.Condition{
			Type:               recoveryPointCondition,
			Status:             metav1.ConditionTrue,
			Reason:             "Taken",
			Message:            fmt.Sprintf("restic snapshot %s in the repository of Secret %q", id, repo),
			ObservedGeneration: rs.Generation,
		})
		if err := r.Status().Update(ctx, rs); err != nil {
			return false, ctrl.Result{}, err
		}
		return false, ctrl.Result{RequeueAfter: time.Nanosecond}, nil
	case jobPermanentlyFailed(job):
		return r.failRecoveryPoint(ctx, rs, fmt.Sprintf(
			"recovery point of server %q failed, so the restore did not start and no data was changed; the server stays suspended: %s",
			rs.Spec.ServerRef.Name, recoveryPointJobFailure(r.restoreJobFailure(ctx, job))))
	default:
		return false, ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
}

func (r *RestoreReconciler) createRecoveryPointJob(
	ctx context.Context, rs *gameplanev1alpha1.Restore, gs *gameplanev1alpha1.GameServer,
	tmpl *gameplanev1alpha1.GameTemplate, want recoveryPointSource,
) (bool, ctrl.Result, error) {
	stopped, progressed, err := r.restoreTargetStopped(ctx, gs)
	if err != nil {
		return false, ctrl.Result{}, err
	}
	if progressed {
		return false, ctrl.Result{RequeueAfter: time.Nanosecond}, nil
	}
	if !stopped {
		return false, ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	backoff, deadline := resolveJobLimits(r.JobBackoffLimit, r.JobActiveDeadlineSeconds)
	appliedFSGroup, err := appliedBackupFSGroup(ctx, r.apiReader(), gs, tmpl)
	if err != nil {
		return false, ctrl.Result{}, err
	}
	runAs, err := appliedBackupRunAs(ctx, r.apiReader(), gs, tmpl)
	if err != nil {
		return false, ctrl.Result{}, err
	}
	podSpec := r.buildRecoveryPointPodSpec(rs, gs, tmpl, want, appliedFSGroup)
	runAs.apply(&podSpec)
	if err := applyRepoAccess(ctx, r.apiReader(), rs.Namespace, want.RepoSecretName, want.Approval, &podSpec, r.AgentImage, r.AgentImagePullPolicy); err != nil {
		return false, ctrl.Result{}, err
	}
	policy := r.GameWorkloadPolicy
	if err := policy.placeVolumeWorker(ctx, r.apiReader(), gs, tmpl, &podSpec, policy.boundRecoveryTolerations()); err != nil {
		var rejected workloadPolicyRejection
		if errors.As(err, &rejected) {
			return r.failRecoveryPoint(ctx, rs, rejected.Error())
		}
		return false, ctrl.Result{}, err
	}
	podSpec.RestartPolicy = corev1.RestartPolicyNever
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      restoreRecoveryPointJobName(rs),
			Namespace: rs.Namespace,
			Annotations: map[string]string{
				restoreTargetAnnotation:     rs.Annotations[restoreTargetAnnotation],
				recoveryPointRepoAnnotation: want.RepoSecretName,
			},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoff,
			ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
					backupRestoreJobLabel:     backupRestoreJobValue,
					restoreUIDLabel:           string(rs.UID),
					restoreRecoveryPointLabel: "true",
				}},
				Spec: podSpec,
			},
		},
	}
	if uid, pinned := want.Approval[accessDestinationUID]; pinned {
		job.Annotations[accessDestinationUID] = uid
	}
	if err := controllerutil.SetControllerReference(rs, job, r.Scheme); err != nil {
		return false, ctrl.Result{}, err
	}
	if err := r.Create(ctx, job); err != nil && !apierrors.IsAlreadyExists(err) {
		return false, ctrl.Result{}, err
	}
	return false, ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}

// buildRecoveryPointPodSpec reuses the backup Pod builder, so the recovery
// point is captured the way a Backup is: same image, resources, security
// context, repository environment and read-only data mounts. With
// want.Volumes it captures those all-data roots (the pinned recovery plan of
// a v2 restore, or every volume of an upload target).
func (r *RestoreReconciler) buildRecoveryPointPodSpec(
	rs *gameplanev1alpha1.Restore, gs *gameplanev1alpha1.GameServer,
	tmpl *gameplanev1alpha1.GameTemplate, want recoveryPointSource, appliedFSGroup *int64,
) corev1.PodSpec {
	b := &gameplanev1alpha1.Backup{Spec: gameplanev1alpha1.BackupSpec{
		ServerRef: rs.Spec.ServerRef,
		RepoRef:   &gameplanev1alpha1.SecretKeySelector{Name: want.RepoSecretName},
		Tags:      []string{recoveryPointTag, "restore-uid-" + string(rs.UID)},
	}}
	if want.Volumes != nil {
		b.Spec.VolumePolicy = "all-data"
		b.Status.CaptureManifest = &gameplanev1alpha1.BackupCaptureManifest{Volumes: want.Volumes}
	}
	// No AgentImage: the recovery point needs no build report, so the optional
	// recovery-build init container (one more way to fail) is left out.
	builder := &BackupReconciler{
		ResticImage:     r.ResticImage,
		BackupResources: r.BackupResources,
	}
	spec := builder.buildBackupPodSpec(b, tmpl, appliedFSGroup)
	spec.AutomountServiceAccountToken = ptrTo(false)
	worker := &spec.Containers[0]
	// The same host as the server's Backups, so restic uses their snapshots as
	// the parent and the recovery point costs only what changed.
	args := append(append([]string{}, worker.Args...), "--host", "gameplane-"+string(gs.UID))
	worker.Command = []string{"/bin/sh", "-c"}
	worker.Args = append([]string{recoveryPointScript, "recovery-point"}, args...)
	worker.TerminationMessagePolicy = corev1.TerminationMessageReadFile
	return spec
}

// recoveryPointSnapshotID reads the snapshot ID the succeeded worker wrote to
// its termination message. Pods are matched by the label of this Job's
// template and by their controlling Job, so no other Pod can supply an ID.
func (r *RestoreReconciler) recoveryPointSnapshotID(ctx context.Context, job *batchv1.Job) (string, error) {
	var pods corev1.PodList
	if err := r.apiReader().List(ctx, &pods, client.InNamespace(job.Namespace), client.MatchingLabels{restoreRecoveryPointLabel: "true"}); err != nil {
		return "", fmt.Errorf("list recovery point pods: %w", err)
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		if owner == nil || owner.APIVersion != batchv1.SchemeGroupVersion.String() || owner.Kind != "Job" || owner.Name != job.Name ||
			job.UID == "" || owner.UID != job.UID || pod.DeletionTimestamp != nil || pod.Status.Phase != corev1.PodSucceeded {
			continue
		}
		for _, status := range pod.Status.ContainerStatuses {
			terminated := status.State.Terminated
			if status.Name != recoveryPointContainer || terminated == nil || terminated.ExitCode != 0 {
				continue
			}
			if id := strings.TrimSpace(terminated.Message); preRestoreSnapshotIDPattern.MatchString(id) {
				return id, nil
			}
		}
	}
	return "", errors.New("no succeeded worker reported a snapshot ID")
}
