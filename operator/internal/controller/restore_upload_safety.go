package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// Spec 048: the copy worker copies every target volume onto the staging claim
// before it replaces any, and puts the touched volumes back when the copy
// fails. When the copy Pod dies instead, the operator starts rollback workers,
// <restore>-rollback-<n>, which read the journal on the staging claim. After
// maxRollbackAttempts failures the staging claim is kept, with the old data,
// for the spec 049 keep window and SafetyCopyCleanupReconciler deletes it
// afterwards.

const (
	// uploadRollbackMode is the archive-worker mode that puts the old data back.
	uploadRollbackMode = "rollback"
	// maxRollbackAttempts bounds the rollback Pods of one restore (OD-2 A).
	maxRollbackAttempts int32 = 3
	// rollbackRetryDelay is the wait between two rollback Pods.
	rollbackRetryDelay = 2 * time.Minute
	// rollbackPendingTimeout bounds how long a rollback Pod may wait to start
	// (for example on a node that is gone) before it counts as failed.
	rollbackPendingTimeout = 30 * time.Minute
	// maxSafetyCopyVolumes is the most target volumes a server has: primary,
	// four extra volumes and the loader volume.
	maxSafetyCopyVolumes = 6
	// maxSafetyCopyErrorBytes matches the worker's error limit.
	maxSafetyCopyErrorBytes = 1024

	// safetyCopyKeptLabel marks a staging claim kept with the old data.
	safetyCopyKeptLabel = "restore.gameplane.local/safety-copy-kept"
	// safetyCopyKeepUntilAnnotation is when a kept claim is deleted (RFC 3339,
	// UTC); absent keeps it until an admin deletes it.
	safetyCopyKeepUntilAnnotation = "restore.gameplane.local/safety-copy-keep-until"
	// copyWithoutSafetyAnnotation marks a Restore whose copy Pod was started
	// by an operator before 048 and keeps no old data.
	copyWithoutSafetyAnnotation = "restore.gameplane.local/copy-without-safety"
	// rollbackFailedAtAnnotation is "<attempt>@<RFC 3339 time>": when rollback
	// attempt n was found gone or was removed, so the next one waits
	// rollbackRetryDelay from then.
	rollbackFailedAtAnnotation = "restore.gameplane.local/rollback-failed-at"
)

// Values of the worker's safetyCopy key.
const (
	workerSafetyRemoved        = "removed"
	workerSafetyRolledBack     = "rolled-back"
	workerSafetyRollbackFailed = "rollback-failed"
)

// copyOutcome is the termination message of a copy or rollback worker.
type copyOutcome struct {
	CopiedVolumes   []string `json:"copiedVolumes"`
	Error           string   `json:"error"`
	SafetyCopy      string   `json:"safetyCopy"`
	RestoredVolumes []string `json:"restoredVolumes"`
	RollbackError   string   `json:"rollbackError"`
	TouchedVolumes  []string `json:"touchedVolumes"`
}

// parseCopyOutcome reads a worker termination message. ok is false when there
// is none or it is not the worker's JSON, as when the Pod was killed.
func parseCopyOutcome(message string) (out copyOutcome, ok bool) {
	if strings.TrimSpace(message) == "" {
		return copyOutcome{}, false
	}
	if err := json.Unmarshal([]byte(message), &out); err != nil {
		return copyOutcome{}, false
	}
	return out, true
}

func rollbackPodName(rs *gameplanev1alpha1.Restore, attempt int32) string {
	return uploadObjectName(rs, fmt.Sprintf("-rollback-%d", attempt))
}

func safetyCopyPhase(rs *gameplanev1alpha1.Restore) gameplanev1alpha1.RestoreSafetyCopyPhase {
	if rs.Status.Upload == nil || rs.Status.Upload.SafetyCopy == nil {
		return ""
	}
	return rs.Status.Upload.SafetyCopy.Phase
}

// safetyCopy returns the Restore's safety copy status, creating it.
func safetyCopy(rs *gameplanev1alpha1.Restore) *gameplanev1alpha1.RestoreSafetyCopyStatus {
	if rs.Status.Upload == nil {
		rs.Status.Upload = &gameplanev1alpha1.RestoreUploadStatus{}
	}
	if rs.Status.Upload.SafetyCopy == nil {
		rs.Status.Upload.SafetyCopy = &gameplanev1alpha1.RestoreSafetyCopyStatus{}
	}
	return rs.Status.Upload.SafetyCopy
}

func setSafetyCopyVolumes(sc *gameplanev1alpha1.RestoreSafetyCopyStatus, names []string, state gameplanev1alpha1.SafetyCopyVolumeState) {
	for _, name := range names {
		found := false
		for i := range sc.Volumes {
			if sc.Volumes[i].Name == name {
				sc.Volumes[i].State = state
				found = true
			}
		}
		if !found && len(sc.Volumes) < maxSafetyCopyVolumes {
			sc.Volumes = append(sc.Volumes, gameplanev1alpha1.SafetyCopyVolume{Name: name, State: state})
		}
	}
}

func truncateSafetyError(msg string) string {
	if len(msg) > maxSafetyCopyErrorBytes {
		return msg[:maxSafetyCopyErrorBytes]
	}
	return msg
}

func (r *RestoreReconciler) recordEvent(rs *gameplanev1alpha1.Restore, eventType, reason, message string) {
	if r.EventRecorder == nil {
		return
	}
	r.EventRecorder.Eventf(rs, nil, eventType, reason, reason, "%s", message)
}

// recordSafetyCopyTaking records that the copy Pod is started, so a Pod that
// later disappears leads to a roll-back instead of a second copy.
func (r *RestoreReconciler) recordSafetyCopyTaking(ctx context.Context, rs *gameplanev1alpha1.Restore) error {
	if safetyCopyPhase(rs) != "" {
		return nil
	}
	safetyCopy(rs).Phase = gameplanev1alpha1.SafetyCopyTaking
	if err := r.Status().Update(ctx, rs); err != nil {
		return err
	}
	r.recordEvent(rs, corev1.EventTypeNormal, "SafetyCopyTaken", "the copy worker saves the server's current data on the staging claim before replacing it")
	return nil
}

// podTakesSafetyCopy reports whether copy Pod pod was built with the safety
// copy (spec 048); a Pod of an older operator was not.
func podTakesSafetyCopy(pod *corev1.Pod) bool {
	for _, c := range pod.Spec.Containers {
		for _, env := range c.Env {
			if env.Name == "ARCHIVE_COPY_SAFETY" && env.Value == "true" {
				return true
			}
		}
	}
	return false
}

// copyWithoutSafety reports whether the Restore's copy Pod was started by an
// older operator, without the safety copy.
func copyWithoutSafety(rs *gameplanev1alpha1.Restore) bool {
	return rs.Annotations[copyWithoutSafetyAnnotation] == "true"
}

// markCopyWithoutSafety records on the Restore that its copy Pod takes no
// safety copy, so the answer outlives the Pod.
func (r *RestoreReconciler) markCopyWithoutSafety(ctx context.Context, rs *gameplanev1alpha1.Restore) (ctrl.Result, error) {
	if !copyWithoutSafety(rs) {
		if rs.Annotations == nil {
			rs.Annotations = map[string]string{}
		}
		rs.Annotations[copyWithoutSafetyAnnotation] = "true"
		if err := r.Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: uploadPollInterval}, nil
}

// safetyCopySucceeded records a successful copy: the staging claim, and the
// safety copy on it, are deleted with the other upload objects.
func (r *RestoreReconciler) safetyCopySucceeded(rs *gameplanev1alpha1.Restore, message string) {
	out, ok := parseCopyOutcome(message)
	if !ok || out.SafetyCopy == "" {
		// An older worker took no safety copy.
		if rs.Status.Upload != nil {
			rs.Status.Upload.SafetyCopy = nil
		}
		return
	}
	sc := safetyCopy(rs)
	sc.Phase = gameplanev1alpha1.SafetyCopyRemoved
	setSafetyCopyVolumes(sc, out.CopiedVolumes, gameplanev1alpha1.SafetyCopyVolumeReplaced)
	r.recordEvent(rs, corev1.EventTypeNormal, "SafetyCopyRemoved", "the restore succeeded; the safety copy is deleted with the staging claim")
}

// uploadCopyFailed handles a copy Pod that ended Failed.
func (r *RestoreReconciler) uploadCopyFailed(ctx context.Context, rs *gameplanev1alpha1.Restore, target uploadTarget, message string) (ctrl.Result, error) {
	gs := target.gs
	out, ok := parseCopyOutcome(message)
	switch {
	case ok && out.SafetyCopy == "":
		// An older worker without the safety copy: nothing to keep.
		if rs.Status.Upload != nil {
			rs.Status.Upload.SafetyCopy = nil
		}
		msg := fmt.Sprintf("copy failed partway: data on %s may be partly replaced; the server stays stopped", gs.Name)
		if detail := parseCopyFailure(message); detail != "" {
			msg += ": " + detail
		}
		return r.failUpload(ctx, rs, msg)
	case ok && out.SafetyCopy == workerSafetyRemoved:
		return r.failUnchanged(ctx, rs, out.Error, gs.Name)
	case ok && out.SafetyCopy == workerSafetyRolledBack:
		return r.finishRollback(ctx, rs, out.RestoredVolumes, out.Error, gs.Name)
	}
	if copyWithoutSafety(rs) {
		return r.failUpload(ctx, rs, fmt.Sprintf("copy failed partway: data on %s may be partly replaced; the server stays stopped", gs.Name))
	}
	// Rolling back failed in the copy Pod, or the Pod was killed without a
	// report: rollback Pods take over.
	cause := out.RollbackError
	if cause == "" {
		cause = "the copy worker stopped without a report"
	}
	sc := safetyCopy(rs)
	setSafetyCopyVolumes(sc, out.RestoredVolumes, gameplanev1alpha1.SafetyCopyVolumeRestored)
	setSafetyCopyVolumes(sc, out.TouchedVolumes, gameplanev1alpha1.SafetyCopyVolumeReplacing)
	return r.uploadRollback(ctx, rs, target, cause)
}

// finishRollback fails the restore once every touched volume is back.
func (r *RestoreReconciler) finishRollback(ctx context.Context, rs *gameplanev1alpha1.Restore, restored []string, cause, server string) (ctrl.Result, error) {
	sc := safetyCopy(rs)
	sc.Phase = gameplanev1alpha1.SafetyCopyRolledBack
	setSafetyCopyVolumes(sc, restored, gameplanev1alpha1.SafetyCopyVolumeRestored)
	if cause == "" {
		cause = "the copy of " + server + " was cut off"
	}
	msg := fmt.Sprintf("copy failed: %s; the server's data was put back as it was; the server stays stopped", cause)
	r.recordEvent(rs, corev1.EventTypeWarning, "RolledBack", msg)
	return r.failUpload(ctx, rs, msg)
}

// uploadRollback drives the rollback Pods: at most maxRollbackAttempts, each
// started rollbackRetryDelay after the previous one failed. cause is the
// failure that started the roll-back, recorded on the first call.
func (r *RestoreReconciler) uploadRollback(ctx context.Context, rs *gameplanev1alpha1.Restore, target uploadTarget, cause string) (ctrl.Result, error) {
	sc := safetyCopy(rs)
	if sc.Phase != gameplanev1alpha1.SafetyCopyRollingBack {
		sc.Phase = gameplanev1alpha1.SafetyCopyRollingBack
		if cause != "" {
			sc.LastRollbackError = truncateSafetyError(cause)
		}
		if err := r.Status().Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
		r.recordEvent(rs, corev1.EventTypeWarning, "RollbackStarted", "the copy did not finish; the server's old data is being put back")
		return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
	}
	if sc.RollbackAttempts == 0 {
		return r.startRollbackPod(ctx, rs, target, 1)
	}
	name := rollbackPodName(rs, sc.RollbackAttempts)
	var pod corev1.Pod
	err := r.apiReader().Get(ctx, types.NamespacedName{Namespace: rs.Namespace, Name: name}, &pod)
	if apierrors.IsNotFound(err) {
		// Gone (deleted, or its node removed): the attempt counts as failed.
		failedAt, recorded := rollbackFailedAt(rs, sc.RollbackAttempts)
		if !recorded {
			sc.LastRollbackError = "the rollback worker disappeared"
			r.recordEvent(rs, corev1.EventTypeWarning, "RollbackFailed", sc.LastRollbackError)
			if err := r.recordRollbackFailed(ctx, rs, sc.RollbackAttempts); err != nil {
				return ctrl.Result{}, err
			}
			failedAt = time.Now()
		}
		if sc.RollbackAttempts >= maxRollbackAttempts {
			return r.keepSafetyCopy(ctx, rs, target.gs.Name)
		}
		if wait := rollbackRetryDelay - time.Since(failedAt); wait > 0 {
			if err := r.Status().Update(ctx, rs); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{RequeueAfter: wait}, nil
		}
		return r.startRollbackPod(ctx, rs, target, sc.RollbackAttempts+1)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if pod.DeletionTimestamp != nil && hasSoleController(&pod, rs, "Restore") {
		// Being evicted: it may still write until it is gone.
		return ctrl.Result{RequeueAfter: uploadPollInterval}, nil
	}
	if err := archiveChildReady(&pod, rs, "Restore"); err != nil {
		// Never trust a Pod this Restore does not own: keep the old data.
		sc.LastRollbackError = truncateSafetyError(err.Error())
		return r.keepSafetyCopy(ctx, rs, target.gs.Name)
	}
	switch pod.Status.Phase {
	case corev1.PodSucceeded:
		out, ok := parseCopyOutcome(workerTerminationMessage(&pod))
		if ok && out.SafetyCopy == workerSafetyRemoved {
			// No journal: the copy worker never changed a target.
			return r.failUnchanged(ctx, rs, r.copyFailureDetail(ctx, rs), target.gs.Name)
		}
		if ok && out.SafetyCopy == workerSafetyRolledBack {
			return r.finishRollback(ctx, rs, out.RestoredVolumes, r.copyFailureDetail(ctx, rs), target.gs.Name)
		}
		sc.LastRollbackError = "the rollback worker ended without putting the data back"
	case corev1.PodFailed:
		out, ok := parseCopyOutcome(workerTerminationMessage(&pod))
		switch {
		case ok && out.RollbackError != "":
			sc.LastRollbackError = truncateSafetyError(out.RollbackError)
		case ok && out.Error != "":
			sc.LastRollbackError = truncateSafetyError(out.Error)
		default:
			sc.LastRollbackError = "the rollback worker stopped without a report"
		}
		if ok && out.SafetyCopy == workerSafetyRollbackFailed {
			setSafetyCopyVolumes(sc, out.RestoredVolumes, gameplanev1alpha1.SafetyCopyVolumeRestored)
			setSafetyCopyVolumes(sc, out.TouchedVolumes, gameplanev1alpha1.SafetyCopyVolumeReplacing)
		}
	case corev1.PodPending:
		if time.Since(pod.CreationTimestamp.Time) < rollbackPendingTimeout {
			return ctrl.Result{RequeueAfter: uploadPollInterval}, nil
		}
		// It never started (a node that is gone, an image that cannot be
		// pulled): it is removed and counts as failed. It may start just
		// before the delete, so the next attempt waits until it is gone and
		// the retry delay has passed.
		if err := deleteArchiveChild(ctx, r.Client, r.apiReader(), rs, "Restore", &pod); err != nil {
			return ctrl.Result{}, err
		}
		sc.LastRollbackError = "the rollback worker did not start within 30 minutes"
		r.recordEvent(rs, corev1.EventTypeWarning, "RollbackFailed", sc.LastRollbackError)
		if err := r.recordRollbackFailed(ctx, rs, sc.RollbackAttempts); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.Status().Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: uploadPollInterval}, nil
	default:
		return ctrl.Result{RequeueAfter: uploadPollInterval}, nil
	}
	r.recordEvent(rs, corev1.EventTypeWarning, "RollbackFailed", sc.LastRollbackError)
	if sc.RollbackAttempts >= maxRollbackAttempts {
		return r.keepSafetyCopy(ctx, rs, target.gs.Name)
	}
	if wait := rollbackRetryDelay - time.Since(podFinishedAt(&pod)); wait > 0 {
		if err := r.Status().Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: wait}, nil
	}
	return r.startRollbackPod(ctx, rs, target, sc.RollbackAttempts+1)
}

// rollbackFailedAt returns when rollback attempt failed, if recorded.
func rollbackFailedAt(rs *gameplanev1alpha1.Restore, attempt int32) (time.Time, bool) {
	n, at, ok := strings.Cut(rs.Annotations[rollbackFailedAtAnnotation], "@")
	if !ok || n != fmt.Sprint(attempt) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

// recordRollbackFailed records on the Restore that rollback attempt failed
// now. Only the metadata is written; the caller writes the status.
func (r *RestoreReconciler) recordRollbackFailed(ctx context.Context, rs *gameplanev1alpha1.Restore, attempt int32) error {
	status := rs.Status.DeepCopy()
	if rs.Annotations == nil {
		rs.Annotations = map[string]string{}
	}
	rs.Annotations[rollbackFailedAtAnnotation] = fmt.Sprintf("%d@%s", attempt, time.Now().UTC().Format(time.RFC3339))
	if err := r.Update(ctx, rs); err != nil {
		return err
	}
	rs.Status = *status
	return nil
}

// failUnchanged fails a restore whose copy stopped before any target volume
// changed: the staging claim goes with the other upload objects, and cleanup
// starts the server again (FR-002, see failedUnchanged).
func (r *RestoreReconciler) failUnchanged(ctx context.Context, rs *gameplanev1alpha1.Restore, cause, server string) (ctrl.Result, error) {
	safetyCopy(rs).Phase = gameplanev1alpha1.SafetyCopyRemoved
	if cause == "" {
		cause = "the copy of " + server + " was cut off"
	}
	return r.failUpload(ctx, rs, fmt.Sprintf("copy failed before any volume of %s changed: %s; the server is started again", server, cause))
}

// failedUnchanged reports whether a failed upload restore ended before any of
// the server's volumes changed: its safety copy was removed and no volume was
// replaced or put back. Cleanup then starts the server again (FR-002).
func failedUnchanged(rs *gameplanev1alpha1.Restore) bool {
	if rs.Status.Phase != gameplanev1alpha1.RestorePhaseFailed || safetyCopyPhase(rs) != gameplanev1alpha1.SafetyCopyRemoved {
		return false
	}
	for _, v := range rs.Status.Upload.SafetyCopy.Volumes {
		switch v.State {
		case gameplanev1alpha1.SafetyCopyVolumeSaving, gameplanev1alpha1.SafetyCopyVolumeSaved:
		default:
			return false
		}
	}
	return true
}

// copyFailureDetail returns the copy Pod's error, or "" when it is gone or
// reported none.
func (r *RestoreReconciler) copyFailureDetail(ctx context.Context, rs *gameplanev1alpha1.Restore) string {
	var pod corev1.Pod
	key := types.NamespacedName{Namespace: rs.Namespace, Name: uploadObjectName(rs, uploadCopySuffix)}
	if err := r.apiReader().Get(ctx, key, &pod); err != nil || !hasSoleController(&pod, rs, "Restore") {
		return ""
	}
	out, ok := parseCopyOutcome(workerTerminationMessage(&pod))
	if !ok {
		return ""
	}
	return out.Error
}

// podFinishedAt returns when the worker container ended, or when the Pod was
// created if that is not reported.
func podFinishedAt(pod *corev1.Pod) time.Time {
	for _, st := range pod.Status.ContainerStatuses {
		if st.State.Terminated != nil && !st.State.Terminated.FinishedAt.IsZero() {
			return st.State.Terminated.FinishedAt.Time
		}
	}
	return pod.CreationTimestamp.Time
}

// startRollbackPod creates rollback Pod attempt and records the attempt.
func (r *RestoreReconciler) startRollbackPod(ctx context.Context, rs *gameplanev1alpha1.Restore, target uploadTarget, attempt int32) (ctrl.Result, error) {
	pod, reason, err := r.uploadWorkerPod(ctx, rs, target, rollbackPodName(rs, attempt), uploadRollbackMode)
	if err != nil {
		return ctrl.Result{}, err
	}
	if reason != "" {
		// The worker cannot be built (claim or user gone): keep the old data.
		safetyCopy(rs).LastRollbackError = truncateSafetyError(reason)
		return r.keepSafetyCopy(ctx, rs, target.gs.Name)
	}
	if err := r.ensureRollbackPod(ctx, rs, pod); err != nil {
		return ctrl.Result{}, err
	}
	sc := safetyCopy(rs)
	if sc.RollbackAttempts != attempt {
		sc.RollbackAttempts = attempt
		if err := r.Status().Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: uploadPollInterval}, nil
}

// ensureRollbackPod creates rollback Pod pod. Unlike the other upload objects
// it is also created for a Restore being deleted: the finalizer holds the
// Restore until the roll-back ends, so the Pod always has its owner.
func (r *RestoreReconciler) ensureRollbackPod(ctx context.Context, rs *gameplanev1alpha1.Restore, pod *corev1.Pod) error {
	if rs.DeletionTimestamp.IsZero() {
		return r.ensureUploadObject(ctx, rs, pod)
	}
	var existing corev1.Pod
	err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(pod), &existing)
	if err == nil {
		return archiveChildReady(&existing, rs, "Restore")
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get rollback pod %s: %w", pod.Name, err)
	}
	if err := controllerutil.SetControllerReference(rs, pod, r.Scheme); err != nil {
		return fmt.Errorf("set owner of rollback pod %s: %w", pod.Name, err)
	}
	if err := r.Create(ctx, pod); err != nil {
		return fmt.Errorf("create rollback pod %s: %w", pod.Name, err)
	}
	return nil
}

// uploadWorkerPod builds a copy or rollback worker for target, as the
// server's applied user on the targets' node. reason is set when the restore
// cannot go on.
func (r *RestoreReconciler) uploadWorkerPod(
	ctx context.Context, rs *gameplanev1alpha1.Restore, target uploadTarget, name, mode string,
) (*corev1.Pod, string, error) {
	fsGroup, err := appliedBackupFSGroup(ctx, r.apiReader(), target.gs, target.tmpl)
	if err != nil {
		return nil, "", err
	}
	sel, err := r.targetNodeSelector(ctx, target.volumes)
	if err != nil {
		return nil, "", err
	}
	kind := ""
	if up := rs.Status.Upload; up != nil {
		kind = up.Kind
		// A capture format 1 archive is copied like a plain one: its single
		// data folder fills the game's data claim.
		if up.Manifest != nil && legacyArchiveLayout(kind, up.Manifest.Volumes, target.archiveTarget().VolumeNames) {
			kind = "plain"
		}
	}
	var staging corev1.PersistentVolumeClaim
	if err := r.apiReader().Get(ctx, client.ObjectKey{Namespace: rs.Namespace, Name: uploadObjectName(rs, uploadStagingSuffix)}, &staging); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, "archive staging claim is missing", nil
		}
		return nil, "", err
	}
	if reason := archiveChildNotReadyReason(&staging, rs, "Restore"); reason != "" {
		return nil, reason, nil
	}
	runAs, reason, err := r.uploadCopyRunAs(ctx, rs, target)
	if err != nil || reason != "" {
		return nil, reason, err
	}
	pod := r.buildUploadWorkerPod(rs, name, mode, target, kind, sel, fsGroup)
	runAs.apply(&pod.Spec)
	return pod, "", nil
}

// keepSafetyCopy fails the restore and keeps the staging claim, with the old
// data on it, for the keep window.
func (r *RestoreReconciler) keepSafetyCopy(ctx context.Context, rs *gameplanev1alpha1.Restore, server string) (ctrl.Result, error) {
	sc := safetyCopy(rs)
	name, keepUntil, err := r.keepStagingClaim(ctx, rs)
	if err != nil {
		return ctrl.Result{}, err
	}
	if name == "" {
		sc.Phase = gameplanev1alpha1.SafetyCopyLost
		msg := fmt.Sprintf("putting the old data of %s back failed: %s; the staging claim with the old data is gone, so the server's data may be partly replaced; the server stays stopped", server, sc.LastRollbackError)
		r.recordEvent(rs, corev1.EventTypeWarning, "SafetyCopyLost", msg)
		return r.failUpload(ctx, rs, msg)
	}
	sc.Phase = gameplanev1alpha1.SafetyCopyKept
	sc.KeptClaimName = name
	sc.KeepUntil = keepUntil
	until := "until an administrator deletes it"
	if keepUntil != nil {
		until = "until " + keepUntil.UTC().Format(time.RFC3339)
	}
	tries := fmt.Sprintf("failed %d times", sc.RollbackAttempts)
	if sc.RollbackAttempts == 0 {
		tries = "could not start"
	}
	volumes := "volumes of " + server
	if touched := touchedVolumeNames(sc); len(touched) > 0 {
		volumes = "volumes " + strings.Join(touched, ", ") + " of " + server
	}
	msg := fmt.Sprintf("copy failed and putting the old data back %s: %s; %s may be partly replaced; the old data is kept on claim %s %s; the server stays stopped",
		tries, sc.LastRollbackError, volumes, name, until)
	r.recordEvent(rs, corev1.EventTypeWarning, "SafetyCopyKept", msg)
	return r.failUpload(ctx, rs, msg)
}

// keepStagingClaim takes the Restore's owner reference off the staging claim
// and labels it for SafetyCopyCleanupReconciler. It returns the claim name, or
// "" when the claim is gone or not this Restore's.
func (r *RestoreReconciler) keepStagingClaim(ctx context.Context, rs *gameplanev1alpha1.Restore) (string, *metav1.Time, error) {
	var pvc corev1.PersistentVolumeClaim
	key := client.ObjectKey{Namespace: rs.Namespace, Name: uploadObjectName(rs, uploadStagingSuffix)}
	if err := r.apiReader().Get(ctx, key, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return "", nil, nil
		}
		return "", nil, err
	}
	if pvc.Labels[safetyCopyKeptLabel] == "true" && pvc.Annotations[recoveryPointRestoreUIDAnnotation] == string(rs.UID) {
		return pvc.Name, keptUntil(&pvc), nil
	}
	if !hasSoleController(&pvc, rs, "Restore") || !pvc.DeletionTimestamp.IsZero() {
		return "", nil, nil
	}
	refs := pvc.OwnerReferences[:0]
	for _, ref := range pvc.OwnerReferences {
		if ref.UID != rs.UID {
			refs = append(refs, ref)
		}
	}
	pvc.OwnerReferences = refs
	if pvc.Labels == nil {
		pvc.Labels = map[string]string{}
	}
	pvc.Labels[safetyCopyKeptLabel] = "true"
	if pvc.Annotations == nil {
		pvc.Annotations = map[string]string{}
	}
	pvc.Annotations[recoveryPointRestoreNameAnnotation] = rs.Name
	pvc.Annotations[recoveryPointRestoreUIDAnnotation] = string(rs.UID)
	if r.SafetyCopyKeepDays > 0 {
		until := time.Now().UTC().Add(time.Duration(r.SafetyCopyKeepDays) * 24 * time.Hour).Truncate(time.Second)
		pvc.Annotations[safetyCopyKeepUntilAnnotation] = until.Format(time.RFC3339)
	}
	if err := r.Update(ctx, &pvc); err != nil {
		return "", nil, fmt.Errorf("keep staging claim %s: %w", pvc.Name, err)
	}
	return pvc.Name, keptUntil(&pvc), nil
}

// keptUntil reads the keep-until annotation; nil keeps the claim for good.
func keptUntil(pvc *corev1.PersistentVolumeClaim) *metav1.Time {
	until, err := time.Parse(time.RFC3339, pvc.Annotations[safetyCopyKeepUntilAnnotation])
	if err != nil {
		return nil
	}
	t := metav1.NewTime(until)
	return &t
}

// keepClaimOnDelete keeps the staging claim when a Restore is deleted while
// its old data may only exist there: the copy or a roll-back was running.
func (r *RestoreReconciler) keepClaimOnDelete(ctx context.Context, rs *gameplanev1alpha1.Restore) error {
	switch safetyCopyPhase(rs) {
	case gameplanev1alpha1.SafetyCopyTaking, gameplanev1alpha1.SafetyCopyRollingBack:
	default:
		return nil
	}
	if rs.Status.Phase == gameplanev1alpha1.RestorePhaseSucceeded || rs.Status.Phase == gameplanev1alpha1.RestorePhaseFailed {
		return nil
	}
	name, _, err := r.keepStagingClaim(ctx, rs)
	if err == nil && name != "" {
		r.recordEvent(rs, corev1.EventTypeWarning, "SafetyCopyKept", "the restore was deleted during the copy; the server's old data is kept on claim "+name)
	}
	return err
}

// touchedVolumeNames lists the volumes the status says may be partly
// replaced.
func touchedVolumeNames(sc *gameplanev1alpha1.RestoreSafetyCopyStatus) []string {
	var names []string
	for _, v := range sc.Volumes {
		switch v.State {
		case gameplanev1alpha1.SafetyCopyVolumeReplacing, gameplanev1alpha1.SafetyCopyVolumeReplaced, gameplanev1alpha1.SafetyCopyVolumeRestoring:
			names = append(names, v.Name)
		}
	}
	return names
}

// safetyCopyInUse reports whether the staging claim may hold the only copy of
// the server's old data: the copy Pod or a rollback Pod ran.
func safetyCopyInUse(rs *gameplanev1alpha1.Restore) bool {
	switch safetyCopyPhase(rs) {
	case gameplanev1alpha1.SafetyCopyTaking, gameplanev1alpha1.SafetyCopyRollingBack:
		return true
	}
	return false
}

// keepForFailure keeps the staging claim of a restore that fails for another
// reason while its safety copy is in use, and returns the text that says so.
func (r *RestoreReconciler) keepForFailure(ctx context.Context, rs *gameplanev1alpha1.Restore) (string, error) {
	name, keepUntil, err := r.keepStagingClaim(ctx, rs)
	if err != nil {
		return "", err
	}
	sc := safetyCopy(rs)
	if name == "" {
		sc.Phase = gameplanev1alpha1.SafetyCopyLost
		text := "; the staging claim with the old data is gone, so the server's volumes may be partly replaced"
		r.recordEvent(rs, corev1.EventTypeWarning, "SafetyCopyLost", "the restore failed during the copy"+text)
		return text, nil
	}
	sc.Phase = gameplanev1alpha1.SafetyCopyKept
	sc.KeptClaimName = name
	sc.KeepUntil = keepUntil
	until := "until an administrator deletes it"
	if keepUntil != nil {
		until = "until " + keepUntil.UTC().Format(time.RFC3339)
	}
	text := fmt.Sprintf("; the server's volumes may be partly replaced; the old data is kept on claim %s %s", name, until)
	r.recordEvent(rs, corev1.EventTypeWarning, "SafetyCopyKept", "the restore failed during the copy"+text)
	return text, nil
}
