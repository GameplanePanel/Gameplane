package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	appsv1 "k8s.io/api/apps/v1"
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

const (
	backupWorkerSourceAnnotation     = "backup.gameplane.local/worker-source"
	backupAuthorizedWorkerAnnotation = "backup.gameplane.local/authorized-worker"
	backupStartTokenKey              = "start"
	backupWorkerProtocolAnnotation   = "backup.gameplane.local/worker-protocol"
)

// transientReadError reports an API or transport failure that a later pass can clear.
// Such failures requeue rather than abort a copy that may still be healthy.
func transientReadError(err error) bool {
	var netErr net.Error
	return apierrors.IsServiceUnavailable(err) || apierrors.IsTooManyRequests(err) || apierrors.IsTimeout(err) ||
		apierrors.IsServerTimeout(err) || apierrors.IsInternalError(err) || apierrors.IsConflict(err) ||
		apierrors.IsUnexpectedServerError(err) || errors.As(err, &netErr) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// The waiting worker never reads source files until the operator authorizes
// this exact Backup/pod/source generation. Repository preparation takes a
// shared restic lock; later lock contention is bounded by the copy timeout.
// Values and tags are arguments/environment, never interpolated shell code.
const resticWorkerScript = `set -eu
for utility in timeout date cat touch sleep restic; do command -v "$utility" >/dev/null; done
timeout -s TERM -k 5 1 /bin/sh -c ':'
test -d /tmp && test -w /tmp
restic snapshots --json --retry-lock 10m >/dev/null
touch /tmp/prepared
while :; do
  now=$(date +%s)
  if [ -r /start/start ]; then
    token=$(cat /start/start)
    if [ -n "$token" ]; then
      read -r version backup pod source expires extra <<EOF
$token
EOF
      if [ "$version" = v1 ] && [ "$backup" = "$BACKUP_UID" ] && [ "$pod" = "$POD_UID" ] && [ "$source" = "$SOURCE_ID" ] && [ -z "$extra" ]; then
        case "$expires" in ''|*[!0-9]*) exit 1;; esac
        remaining=$((expires - now))
        [ "$remaining" -gt 0 ] || exit 1
        exec timeout -s TERM -k 5 "$remaining" restic "$@"
      fi
    fi
  fi
  [ "$now" -lt "$PREPARATION_EXPIRES" ] || exit 1
  sleep 1
done
`

type backupWorkerSource struct {
	PodUID      types.UID           `json:"podUID,omitempty"`
	NodeName    string              `json:"nodeName,omitempty"`
	Tolerations []corev1.Toleration `json:"tolerations,omitempty"`
}

func backupStartConfigMapName(b *gameplanev1alpha1.Backup) string {
	// Backup names may be a full DNS subdomain; a fixed hash avoids suffix
	// overflow and keeps same-name replacement authorization separate.
	return fmt.Sprintf("backup-start-%x", sha256.Sum256([]byte(b.Name+"/"+string(b.UID))))[:61]
}

func backupWorkerSourceID(b *gameplanev1alpha1.Backup) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(b.Annotations[backupTargetAnnotation]+b.Annotations[backupPreparationAnnotation]+b.Annotations[backupWorkerSourceAnnotation])))
}

// Raw copies retain their no-agent behavior while pinning any observed game
// pod for placement and rejecting a replacement before authorization. The
// stronger stopped/live proof remains #716's preparation for protected copies.
// A nil source means the initial workload has not reached a stable node yet.
func (r *BackupReconciler) prepareBackupWorkerSource(ctx context.Context, b *gameplanev1alpha1.Backup, gs *gameplanev1alpha1.GameServer) (*backupWorkerSource, error) {
	var source backupWorkerSource
	var pod corev1.Pod
	err := r.backupAPIReader().Get(ctx, client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.ServerRef.Name + "-0"}, &pod)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}
	var ss appsv1.StatefulSet
	if err := r.backupAPIReader().Get(ctx, client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.ServerRef.Name}, &ss); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: source workload absent after fencing", errBackupSourceChanged)
		}
		return nil, err
	}
	if gs == nil || !currentServerWorkload(&ss, gs) {
		return nil, fmt.Errorf("%w: source workload has a different owner", errBackupSourceChanged)
	}
	source.Tolerations = ss.Spec.Template.Spec.Tolerations
	if err == nil {
		if !soleWorkloadController(&pod, &ss, "StatefulSet") || !pod.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("%w: source pod is not an active owned workload", errBackupSourceChanged)
		}
		source.PodUID, source.NodeName, source.Tolerations = pod.UID, pod.Spec.NodeName, pod.Spec.Tolerations
	}
	if stored := b.Annotations[backupWorkerSourceAnnotation]; stored != "" {
		var previous backupWorkerSource
		if err := json.Unmarshal([]byte(stored), &previous); err != nil {
			return nil, fmt.Errorf("%w: decode worker source: %w", errBackupSourceChanged, err)
		}
		if previous.PodUID != source.PodUID || previous.NodeName != source.NodeName {
			return nil, fmt.Errorf("%w: worker source relocated or replaced", errBackupSourceChanged)
		}
		return &previous, nil
	}
	// The StatefulSet controller and scheduler may still be establishing the
	// first pod. Do not freeze an absent UID or empty node into the worker's
	// immutable source ID and then mistake normal startup for replacement.
	// An intentionally stopped workload remains eligible without any pod.
	if (err == nil && pod.Spec.NodeName == "") || (apierrors.IsNotFound(err) && (ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0)) {
		return nil, nil
	}
	encoded, err := json.Marshal(source)
	if err != nil {
		return nil, err
	}
	patchBackupAnnotations(b, map[string]string{backupWorkerSourceAnnotation: string(encoded)})
	return &source, r.Update(ctx, b)
}

// missingDataVolume names the server's data volume when it is gone or has no
// storage, so a Backup that cannot start says why. Otherwise it is empty.
func (r *BackupReconciler) missingDataVolume(ctx context.Context, b *gameplanev1alpha1.Backup) string {
	key := client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.ServerRef.Name + "-data"}
	var claim corev1.PersistentVolumeClaim
	err := r.backupAPIReader().Get(ctx, key, &claim)
	switch {
	case apierrors.IsNotFound(err):
		return fmt.Sprintf(": game volume %s does not exist", key)
	case err == nil && !claim.DeletionTimestamp.IsZero():
		return fmt.Sprintf(": game volume %s is being deleted", key)
	case err == nil && claim.Spec.VolumeName == "" && claim.Status.Phase == corev1.ClaimPending:
		return fmt.Sprintf(": game volume %s has no storage yet", key)
	}
	return ""
}

func (r *BackupReconciler) buildPreparedBackupPodSpec(b *gameplanev1alpha1.Backup, tmpl *gameplanev1alpha1.GameTemplate, source *backupWorkerSource, serverUID types.UID, deadline time.Time, appliedFSGroup ...*int64) corev1.PodSpec {
	spec := r.buildBackupPodSpec(b, tmpl, appliedFSGroup...)
	automount := false
	spec.AutomountServiceAccountToken = &automount
	spec.Tolerations = source.Tolerations
	if source.NodeName != "" {
		term := corev1.NodeSelectorTerm{MatchFields: []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{source.NodeName}}}}
		affinity := &corev1.NodeAffinity{PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{{Weight: 100, Preference: term}}}
		if r.HardSameNode {
			affinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{term}}
		}
		spec.Affinity = &corev1.Affinity{NodeAffinity: affinity}
	}
	spec.Volumes = append(spec.Volumes, corev1.Volume{Name: "start", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: backupStartConfigMapName(b)}}}})
	worker := &spec.Containers[0]
	// The default Restic parent group includes the source host. A Job's
	// hostname changes every run, while the bound GameServer UID survives
	// pod replacements and changes when a server is recreated.
	worker.Args = append(worker.Args, "--host", "gameplane-"+string(serverUID))
	worker.Command = []string{"/bin/sh", "-c"}
	worker.Args = append([]string{resticWorkerScript, "backup-worker"}, worker.Args...)
	worker.Env = append(worker.Env, corev1.EnvVar{Name: "BACKUP_UID", Value: string(b.UID)},
		corev1.EnvVar{Name: "POD_UID", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.uid"}}},
		corev1.EnvVar{Name: "SOURCE_ID", Value: backupWorkerSourceID(b)},
		corev1.EnvVar{Name: "PREPARATION_EXPIRES", Value: strconv.FormatInt(deadline.Unix(), 10)})
	worker.VolumeMounts = append(worker.VolumeMounts, corev1.VolumeMount{Name: "start", MountPath: "/start", ReadOnly: true})
	worker.ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"/bin/sh", "-c", "test -f /tmp/prepared"}}}, PeriodSeconds: 2, FailureThreshold: 1}
	return spec
}

func (r *BackupReconciler) preparedBackupWorker(ctx context.Context, b *gameplanev1alpha1.Backup, job *batchv1.Job) (*corev1.Pod, error) {
	var pods corev1.PodList
	if err := r.backupAPIReader().List(ctx, &pods, client.InNamespace(b.Namespace)); err != nil {
		return nil, err
	}
	var candidate *corev1.Pod
	live := 0
	for i := range pods.Items {
		pod := &pods.Items[i]
		if job.UID == "" || !soleJobController(pod, job) || !liveRestorePod(pod) {
			continue
		}
		live++
		if pod.UID == "" || !pod.DeletionTimestamp.IsZero() || pod.Status.Phase != corev1.PodRunning || pod.Spec.NodeName == "" {
			continue
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue {
				candidate = pod
			}
		}
	}
	if live != 1 {
		return nil, nil
	}
	return candidate, nil
}

// waitForRepository reports that another Job is preparing the repository.
func (r *BackupReconciler) waitForRepository(ctx context.Context, b *gameplanev1alpha1.Backup) (ctrl.Result, error) {
	if err := r.setBackupProgress(ctx, b, repositoryBusyReason, repositoryBusyMessage); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: repositoryBusyRequeue}, nil
}

func (r *BackupReconciler) reconcilePreparedRestic(ctx context.Context, b *gameplanev1alpha1.Backup) (result ctrl.Result, reconcileErr error) {
	authorizedThisPass := false
	defer func() {
		// A previous token must not authorize a waiting worker while a current
		// source/readiness check is unavailable. Revocation does not stop an
		// already running copy, so retain its owner, quiesce debt and deadline.
		// Projection can lag; only actual worker drain permits save-on.
		if !authorizedThisPass && b.Annotations[backupPreparationDeadlineAnnotation] != "" {
			reconcileErr = errors.Join(reconcileErr, r.revokeBackupStart(ctx, b))
		}
	}()
	// Existing Jobs use their original execution protocol. Never replace a
	// running pre-upgrade Job with a gated worker or claim it was prepared.
	var job batchv1.Job
	err := r.backupAPIReader().Get(ctx, backupJobKey(b), &job)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	if err == nil && !hasSoleController(&job, b, "Backup") {
		return r.waitForForeignBackupWorker(ctx, b)
	}
	if err == nil && job.Annotations[backupWorkerProtocolAnnotation] != "v1" {
		if res, err := r.prepareBackupQuiesce(ctx, b); err != nil || res.RequeueAfter > 0 {
			return res, err
		}
		return r.mirrorJobStatus(ctx, b, &job)
	}
	// Queueing behind another lifecycle owner is not worker preparation and
	// must not consume its budget before this Backup can start preparing.
	if b.Annotations[backupPreparationDeadlineAnnotation] == "" {
		// Wait for another Job's repository preparation here, before this
		// Backup owns the server or has any budget running.
		if job.Name == "" && r.RepositoryGate != nil {
			busy, err := r.RepositoryGate.busy(ctx, r.backupAPIReader(), b.Namespace, b.Spec.RepoRef.Name, backupJobKey(b))
			if err != nil {
				return ctrl.Result{}, err
			}
			if busy {
				return r.waitForRepository(ctx, b)
			}
		}
		claimed, err := r.claimBackupTarget(ctx, b)
		if err != nil {
			if errors.Is(err, errLifecycleGenerationChanged) {
				return r.abortResticCopy(ctx, b, err.Error())
			}
			return ctrl.Result{}, err
		}
		if !claimed {
			return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
		}
	}
	preparation, err := r.backupDeadline(ctx, b, backupPreparationDeadlineAnnotation, backupTimeout(r.PreparationTimeout, DefaultBackupPreparationTimeout))
	if err != nil {
		return r.abortResticCopy(ctx, b, err.Error())
	}
	if b.Annotations[backupAuthorizedWorkerAnnotation] == "" && time.Now().After(preparation) {
		return r.abortResticCopy(ctx, b, "worker preparation deadline exceeded before copy authorization"+r.missingDataVolume(ctx, b))
	}
	deadline, err := resticCopyDeadline(b)
	if err != nil {
		return r.abortResticCopy(ctx, b, err.Error())
	}
	if !deadline.IsZero() {
		finishedInTime := job.Status.Succeeded > 0 && job.Status.CompletionTime != nil && !job.Status.CompletionTime.After(deadline)
		if time.Now().After(deadline) && !finishedInTime {
			return r.abortResticCopy(ctx, b, "backup copy deadline exceeded; copy invalidated")
		}
	}
	if res, err := r.prepareBackupWorkload(ctx, b); err != nil || res.RequeueAfter > 0 {
		return res, err
	}
	// Admission refreshes the target. Read its effective content only after
	// owning the workload fence, so a rollout completed before admission
	// cannot leave the worker using an earlier filesystem layout.
	bound, err := r.ownedBackupTarget(ctx, b)
	if err != nil {
		return ctrl.Result{}, err
	}
	if bound == nil {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	if b.Spec.VolumePolicy == "all-data" {
		if b.Annotations[captureFormatAnnotation] != "all-data-v2" {
			patchBackupAnnotations(b, map[string]string{captureFormatAnnotation: "all-data-v2"})
			if err := r.Update(ctx, b); err != nil {
				return ctrl.Result{}, err
			}
		}
		if err := r.recordBackupManifest(ctx, b, bound); err != nil {
			if transientReadError(err) {
				return ctrl.Result{}, err
			}
			return r.abortResticCopy(ctx, b, err.Error())
		}
		if err := r.validateBackupRecoveryLayout(ctx, b, bound); err != nil {
			if transientReadError(err) {
				return ctrl.Result{}, err
			}
			return r.abortResticCopy(ctx, b, err.Error())
		}
	}
	source, err := r.prepareBackupWorkerSource(ctx, b, bound)
	if err != nil {
		if errors.Is(err, errBackupSourceChanged) {
			return r.abortResticCopy(ctx, b, err.Error())
		}
		return ctrl.Result{}, err
	}
	if source == nil {
		if err := r.setBackupProgress(ctx, b, "WorkerPreparing", "waiting for the source workload to be created and scheduled"+r.missingDataVolume(ctx, b)); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	gate := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: backupStartConfigMapName(b), Namespace: b.Namespace}}
	if _, err := controllerutil.CreateOrUpdate(ctx, r.Client, gate, func() error {
		if !newOrControlledBy(gate, b, "Backup") {
			return fmt.Errorf("copy authorization ConfigMap is not owned by this Backup")
		}
		if gate.Data == nil {
			gate.Data = map[string]string{backupStartTokenKey: ""}
		}
		return controllerutil.SetControllerReference(b, gate, r.Scheme)
	}); err != nil {
		return ctrl.Result{}, err
	}
	createJob := job.Name == ""
	if createJob {
		// Existing workers retain their immutable layout and must continue
		// through authorization/completion even if the template disappears.
		tmpl, _, err := volumeWorkerTemplate(ctx, r.backupAPIReader(), bound)
		if err != nil {
			if transientReadError(err) {
				return ctrl.Result{}, err
			}
			return r.abortResticCopy(ctx, b, "cannot resolve capture template: "+err.Error())
		}
		// The backup mounts the data volume as the server last set it up (spec 030, FR-011).
		appliedFSGroup, err := appliedBackupFSGroup(ctx, r.backupAPIReader(), bound, tmpl)
		if err != nil {
			return ctrl.Result{}, err
		}
		// It reads as the game's user, so files only their owner may read are included.
		runAs, err := appliedBackupRunAs(ctx, r.backupAPIReader(), bound, tmpl)
		if err != nil {
			return ctrl.Result{}, err
		}
		backoff, deadline := resolveJobLimits(r.JobBackoffLimit, r.JobActiveDeadlineSeconds)
		job = batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: backupJobName(b.Name), Namespace: b.Namespace, Annotations: map[string]string{backupWorkerProtocolAnnotation: "v1"}}, Spec: batchv1.JobSpec{BackoffLimit: &backoff, ActiveDeadlineSeconds: &deadline,
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{backupRestoreJobLabel: backupRestoreJobValue, backupUIDLabel: string(b.UID)}}, Spec: r.buildPreparedBackupPodSpec(b, tmpl, source, bound.UID, preparation, appliedFSGroup)}}}
		runAs.apply(&job.Spec.Template.Spec)
		if err := applyRepoAccess(ctx, r.backupAPIReader(), b.Namespace, b.Spec.RepoRef.Name, b.Annotations, &job.Spec.Template.Spec, r.AgentImage, r.AgentImagePullPolicy); err != nil {
			return ctrl.Result{}, err
		}
		job.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyNever
		if err := r.GameWorkloadPolicy.placeVolumeWorker(ctx, r.backupAPIReader(), bound, tmpl, &job.Spec.Template.Spec, nil); err != nil {
			if apierrors.IsNotFound(err) {
				if err := r.setBackupProgress(ctx, b, "WorkerPreparing", "waiting for the game volume"+r.missingDataVolume(ctx, b)); err != nil {
					return ctrl.Result{}, err
				}
				return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
			}
			var rejected workloadPolicyRejection
			if errors.As(err, &rejected) {
				return r.abortResticCopy(ctx, b, rejected.Error())
			}
			return ctrl.Result{}, err
		}
		if err := controllerutil.SetControllerReference(b, &job, r.Scheme); err != nil {
			return ctrl.Result{}, err
		}
	}
	releaseRepository := func() {}
	if createJob {
		release, admitted, err := r.RepositoryGate.admit(ctx, r.backupAPIReader(), &job, b.Spec.RepoRef.Name)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !admitted {
			return r.waitForRepository(ctx, b)
		}
		// Held until the Job exists, so the next check sees it.
		unlock := sync.OnceFunc(release)
		defer unlock()
		releaseRepository = unlock
	}
	// Pin the budget before submitting the first Job. If a preparing Job
	// disappears, its replacement inherits the time left on this Backup.
	// In-flight Backups with a single legacy deadline keep that cutoff.
	if deadline.IsZero() {
		deadline = r.resticJobDeadline(&job)
		patchBackupAnnotations(b, map[string]string{backupCopyDeadlineAnnotation: deadline.UTC().Format(time.RFC3339Nano)})
		if err := r.Update(ctx, b); err != nil {
			return ctrl.Result{}, err
		}
	}
	if createJob {
		if err := r.Create(ctx, &job); err != nil {
			return ctrl.Result{}, err
		}
	}
	releaseRepository()
	if jobPermanentlyFailed(&job) {
		return r.abortResticCopy(ctx, b, r.backupJobFailure(ctx, &job))
	}
	if job.Status.Succeeded > 0 {
		if b.Annotations[backupAuthorizedWorkerAnnotation] == "" {
			return r.abortResticCopy(ctx, b, "backup worker completed without copy authorization")
		}
		return r.mirrorJobStatus(ctx, b, &job)
	}
	worker, err := r.preparedBackupWorker(ctx, b, &job)
	if err != nil {
		return ctrl.Result{}, err
	}
	if worker == nil {
		if err := r.setBackupProgress(ctx, b, "WorkerPreparing", "waiting for a scheduled worker with mounted source and validated repository"); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}
	if !time.Now().Before(deadline) {
		return r.abortResticCopy(ctx, b, "backup copy deadline exceeded before checkpoint")
	}
	if res, err := r.prepareBackupQuiesce(ctx, b); err != nil || res.RequeueAfter > 0 {
		return res, err
	}
	if _, err := r.prepareBackupWorkerSource(ctx, b, bound); err != nil {
		if errors.Is(err, errBackupSourceChanged) {
			return r.abortResticCopy(ctx, b, err.Error())
		}
		return ctrl.Result{}, err
	}
	// Re-read readiness after the RPC. A replacement worker cannot inherit
	// the first pod's authorization, including during a Job retry.
	current, err := r.preparedBackupWorker(ctx, b, &job)
	if err != nil {
		return ctrl.Result{}, err
	}
	if current == nil || current.UID != worker.UID {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}
	deadline, err = resticCopyDeadline(b)
	if err != nil {
		return r.abortResticCopy(ctx, b, err.Error())
	}
	if !time.Now().Before(deadline) {
		return r.abortResticCopy(ctx, b, "backup copy deadline exceeded before start authorization")
	}
	if err := r.finalizeBackupCaptureOutcome(ctx, b); err != nil {
		return ctrl.Result{}, err
	}
	if b.Spec.VolumePolicy == "all-data" {
		changed, err := pinBackupGameBuild(b, current)
		if err != nil {
			return r.abortResticCopy(ctx, b, err.Error())
		}
		if changed {
			if err := r.Status().Update(ctx, b); err != nil {
				return ctrl.Result{}, err
			}
		}
	}
	if b.Annotations[backupAuthorizedWorkerAnnotation] != string(worker.UID) {
		patchBackupAnnotations(b, map[string]string{backupAuthorizedWorkerAnnotation: string(worker.UID)})
		if err := r.Update(ctx, b); err != nil {
			return ctrl.Result{}, err
		}
	}
	if err := r.validateBackupRecoveryLayout(ctx, b, bound); err != nil {
		if transientReadError(err) {
			return ctrl.Result{}, err
		}
		return r.abortResticCopy(ctx, b, err.Error())
	}
	if b.Spec.VolumePolicy == "all-data" {
		if err := validateMountedRecoveryClaims(ctx, r.backupAPIReader(), bound, b.Status.CaptureManifest.Volumes); err != nil {
			if transientReadError(err) {
				return ctrl.Result{}, err
			}
			return r.abortResticCopy(ctx, b, err.Error())
		}
	} else if err := verifyPrimaryCaptureClaim(ctx, r.backupAPIReader(), bound, b); err != nil {
		if transientReadError(err) {
			return ctrl.Result{}, err
		}
		return r.abortResticCopy(ctx, b, err.Error())
	}
	token := fmt.Sprintf("v1 %s %s %s %d\n", b.UID, worker.UID, backupWorkerSourceID(b), deadline.Unix())
	if gate.Data[backupStartTokenKey] != token {
		gate.Data[backupStartTokenKey] = token
		if err := r.Update(ctx, gate); err != nil {
			return ctrl.Result{}, err
		}
	}
	authorizedThisPass = true
	if err := r.setBackupProgress(ctx, b, "WorkerAuthorized", "prepared worker authorized; copy deadline "+deadline.UTC().Format(time.RFC3339)); err != nil {
		return ctrl.Result{}, err
	}
	return r.mirrorJobStatus(ctx, b, &job)
}
