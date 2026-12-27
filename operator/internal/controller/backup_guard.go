package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	backupTargetAnnotation          = "backup.gameplane.local/target"
	backupGuardAnnotation           = "backup.gameplane.local/owner"
	backupUIDLabel                  = "backup.gameplane.local/uid"
	backupRecoveryAnnotation        = "backup.gameplane.local/recovering-owner"
	backupRecoveryLineageAnnotation = "backup.gameplane.local/recovering-owners"
	backupSnapshotAbortAnnotation   = "backup.gameplane.local/snapshot-aborted"
)

type backupIdentity struct {
	Name string    `json:"name"`
	UID  types.UID `json:"uid"`
}

func backupIdentityJSON(name string, uid types.UID) string {
	data, _ := json.Marshal(backupIdentity{Name: name, UID: uid})
	return string(data)
}

func parseBackupIdentity(value string) (backupIdentity, error) {
	var id backupIdentity
	if err := json.Unmarshal([]byte(value), &id); err != nil {
		return id, fmt.Errorf("decode backup identity: %w", err)
	}
	if id.Name == "" || id.UID == "" {
		return id, fmt.Errorf("backup identity requires a name and UID")
	}
	return id, nil
}

func (r *BackupReconciler) backupAPIReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// Serialize protected copies across schedules, requests and operator restarts.
// ResourceVersion on the live GameServer Update is the compare-and-swap. Pin
// the target before claiming it so a crash or a same-name replacement cannot
// redirect cleanup to a different game.
func (r *BackupReconciler) claimBackupTarget(ctx context.Context, b *gameplanev1alpha1.Backup) (bool, error) {
	legacy, err := r.legacyQuiescedBackups(ctx, b)
	if err != nil {
		return false, err
	}
	if len(legacy) > 0 {
		// Already-running pre-upgrade copies must be allowed to finish, but
		// nobody may start a new protected copy until all of their cleanup is
		// confirmed. Each legacy cleanup also waits for all legacy workers.
		if !legacyBackupOwesUnquiesce(b) {
			return false, nil
		}
	}
	var gs gameplanev1alpha1.GameServer
	if err := r.backupAPIReader().Get(ctx, types.NamespacedName{Namespace: b.Namespace, Name: b.Spec.ServerRef.Name}, &gs); err != nil {
		return false, err
	}
	if !gs.DeletionTimestamp.IsZero() {
		return false, fmt.Errorf("backup target is being deleted")
	}
	if value := b.Annotations[backupTargetAnnotation]; value != "" {
		id, err := parseBackupIdentity(value)
		if err != nil {
			return false, err
		}
		if id.Name != gs.Name || id.UID != gs.UID {
			return false, fmt.Errorf("backup target was replaced")
		}
	} else {
		patchBackupAnnotations(b, map[string]string{backupTargetAnnotation: backupIdentityJSON(gs.Name, gs.UID)})
		if err := r.Update(ctx, b); err != nil {
			return false, err
		}
	}
	claimed, err := claimLifecycleOperation(ctx, r.Client, r.backupAPIReader(), &gs,
		backupLifecycleIdentity(&gs, b, backupCleanupPending(b)), r.AgentClient)
	if err != nil || !claimed {
		return false, err
	}
	return r.recoverBackupTarget(ctx, b)
}

func (r *BackupReconciler) recoverBackupTarget(ctx context.Context, b *gameplanev1alpha1.Backup) (bool, error) {
	ids, err := r.backupRecoveryIdentities(ctx, b)
	if err != nil {
		return false, err
	}
	if len(ids) == 0 {
		return true, nil
	}
	for _, id := range ids {
		busy, err := r.backupWorkersLive(ctx, b.Namespace, id, true)
		if err != nil || busy {
			return false, err
		}
	}
	// Legacy owners have no pod UID. Retire them only on positive absence or
	// terminal-pod proof; never bind an old RPC to a newly observed identity.
	gone, err := backupQuiesceProcessGone(ctx, r.backupAPIReader(), b.Namespace, b.Spec.ServerRef.Name, "")
	if err != nil {
		return false, err
	}
	if !gone {
		return false, fmt.Errorf("cannot recover legacy quiesce without proof that the original process is gone")
	}
	delete(b.Annotations, backupRecoveryAnnotation)
	delete(b.Annotations, annoQuiesceAttempted)
	delete(b.Annotations, annoVerifiedFreeze)
	delete(b.Annotations, annoFlushedPod)
	delete(b.Annotations, annoUnquiescedAt)
	if err := r.Update(ctx, b); err != nil {
		return false, err
	}
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil {
		return false, err
	}
	if gs == nil {
		return false, fmt.Errorf("backup lost recovery ownership")
	}
	delete(gs.Annotations, backupRecoveryLineageAnnotation)
	if err := r.Update(ctx, gs); err != nil {
		return false, err
	}
	return true, nil
}

func parseBackupRecoveryLineage(value string) ([]backupIdentity, error) {
	if value == "" {
		return nil, nil
	}
	var ids []backupIdentity
	if err := json.Unmarshal([]byte(value), &ids); err != nil {
		return nil, fmt.Errorf("decode backup recovery lineage: %w", err)
	}
	for _, id := range ids {
		if id.Name == "" || id.UID == "" {
			return nil, fmt.Errorf("backup recovery lineage requires names and UIDs")
		}
	}
	return ids, nil
}

func (r *BackupReconciler) backupRecoveryIdentities(ctx context.Context, b *gameplanev1alpha1.Backup) ([]backupIdentity, error) {
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil {
		return nil, err
	}
	if gs != nil && gs.Annotations[backupRecoveryLineageAnnotation] != "" {
		return parseBackupRecoveryLineage(gs.Annotations[backupRecoveryLineageAnnotation])
	}
	if value := b.Annotations[backupRecoveryAnnotation]; value != "" {
		id, err := parseBackupIdentity(value)
		if err != nil {
			return nil, err
		}
		return []backupIdentity{id}, nil
	}
	return nil, nil
}

func (r *BackupReconciler) backupCleanupWorkersLive(ctx context.Context, b *gameplanev1alpha1.Backup, cancel bool) (bool, error) {
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil {
		return false, err
	}
	if gs != nil && gs.Annotations[lifecycleOperationAnnotation] != "" {
		op, err := parseLifecycleOperation(gs.Annotations[lifecycleOperationAnnotation])
		if err != nil {
			return false, err
		}
		ready, err := recoverLifecycleOperation(ctx, r.Client, r.backupAPIReader(), gs, op, r.AgentClient)
		if err != nil || !ready {
			return !ready, err
		}
	}
	busy, err := r.backupWorkersLive(ctx, b.Namespace, backupIdentity{Name: b.Name, UID: b.UID}, cancel)
	if err != nil || busy {
		return busy, err
	}
	if legacyBackupOwesUnquiesce(b) {
		legacy, err := r.legacyQuiescedBackups(ctx, b)
		if err != nil {
			return false, err
		}
		for i := range legacy {
			other := &legacy[i]
			busy, err := r.backupWorkersLive(ctx, b.Namespace, backupIdentity{Name: other.Name, UID: other.UID}, false)
			if err != nil || busy {
				return busy, err
			}
		}
	}
	ids, err := r.backupRecoveryIdentities(ctx, b)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		busy, err := r.backupWorkersLive(ctx, b.Namespace, id, true)
		if err != nil || busy {
			return busy, err
		}
	}
	return false, nil
}

func legacyBackupOwesUnquiesce(b *gameplanev1alpha1.Backup) bool {
	return b.Annotations[backupTargetAnnotation] == "" && backupCleanupPending(b)
}

func backupCleanupPending(b *gameplanev1alpha1.Backup) bool {
	state := b.Annotations[annoQuiesceAttempted]
	confirmed := b.Annotations[annoUnquiescedAt] != "" && meta.IsStatusConditionTrue(b.Status.Conditions, "Unquiesced")
	return state != "" && state != "unsupported" && !confirmed
}

func (r *BackupReconciler) legacyQuiescedBackups(ctx context.Context, b *gameplanev1alpha1.Backup) ([]gameplanev1alpha1.Backup, error) {
	var backups gameplanev1alpha1.BackupList
	if err := r.backupAPIReader().List(ctx, &backups, client.InNamespace(b.Namespace)); err != nil {
		return nil, err
	}
	var legacy []gameplanev1alpha1.Backup
	for i := range backups.Items {
		candidate := &backups.Items[i]
		if candidate.Spec.ServerRef.Name == b.Spec.ServerRef.Name && legacyBackupOwesUnquiesce(candidate) {
			legacy = append(legacy, *candidate)
		}
	}
	return legacy, nil
}

// A fresh Backup waits for a predecessor's resource. Once admitted, losing its
// worker is terminal; a foreign replacement cannot suspend copy budgets or
// inherit capture authority. Cleanup still waits for this Backup's own workers.
func (r *BackupReconciler) waitForForeignBackupWorker(ctx context.Context, b *gameplanev1alpha1.Backup) (ctrl.Result, error) {
	target, err := r.ownedBackupTarget(ctx, b)
	if err != nil {
		return ctrl.Result{}, err
	}
	if target == nil {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	const message = "capture worker was replaced after lifecycle admission"
	if b.Spec.Strategy == "volume-snapshot" {
		return r.abortVolumeSnapshot(ctx, b, message)
	}
	return r.abortResticCopy(ctx, b, message)
}

func (r *BackupReconciler) prepareBackupWorkload(ctx context.Context, b *gameplanev1alpha1.Backup) (ctrl.Result, error) {
	// A deleted Backup's dependent can outlive its finalizer. Wait before
	// acquiring ownership or pausing saving; never adopt another capture.
	if _, err := r.captureWorker(ctx, b); err != nil {
		if errors.Is(err, errForeignBackupWorker) {
			return r.waitForForeignBackupWorker(ctx, b)
		}
		return ctrl.Result{}, err
	}
	claimed, err := r.claimBackupTarget(ctx, b)
	if err != nil {
		if errors.Is(err, errLifecycleGenerationChanged) {
			_, err = r.fail(ctx, b, err.Error())
			return ctrl.Result{RequeueAfter: time.Nanosecond}, err
		}
		return ctrl.Result{}, err
	}
	if !claimed {
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil {
		return ctrl.Result{}, err
	}
	if gs == nil {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}
	fenced, err := fenceBackupWorkload(ctx, r.Client, r.backupAPIReader(), gs)
	if err != nil {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, err
	}
	ready := false
	if fenced && b.Spec.PowerPolicy == "stop-copy-restart" {
		stopped, stopErr := r.prepareStoppedBackup(ctx, b, gs)
		if stopErr != nil {
			if errors.Is(stopErr, errBackupSourceChanged) {
				return r.abortResticCopy(ctx, b, stopErr.Error())
			}
			return ctrl.Result{}, stopErr
		}
		if !stopped {
			return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
		}
	}
	if fenced {
		ready, err = r.prepareBackupSource(ctx, b, gs)
	} else {
		_, err = r.waitForBackupSource(ctx, b, "source workload is absent or has not observed its fenced rollout")
	}
	if errors.Is(err, errBackupSourceChanged) || errors.Is(err, errBackupSourceStartupTimeout) {
		_, err = r.fail(ctx, b, err.Error())
		return ctrl.Result{RequeueAfter: time.Nanosecond}, err
	}
	if err != nil || !ready {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, err
	}
	return ctrl.Result{}, nil
}

func (r *BackupReconciler) prepareBackupQuiesce(ctx context.Context, b *gameplanev1alpha1.Backup) (ctrl.Result, error) {
	if res, err := r.prepareBackupWorkload(ctx, b); err != nil || res.RequeueAfter > 0 {
		return res, err
	}
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil || gs == nil {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, err
	}
	if err := r.maybeQuiesce(ctx, b); err != nil {
		return ctrl.Result{}, err
	}
	// The Service RPC may overlap a pod replacement. Never start a copy on a
	// different process from the one pinned before the request.
	ready, err := r.prepareBackupSource(ctx, b, gs)
	if errors.Is(err, errBackupSourceChanged) {
		_, err = r.fail(ctx, b, err.Error())
		return ctrl.Result{RequeueAfter: time.Nanosecond}, err
	}
	if err != nil || !ready {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, err
	}
	if err := r.recordBackupManifest(ctx, b, gs); err != nil {
		if errors.Is(err, errForeignBackupWorker) {
			return r.waitForForeignBackupWorker(ctx, b)
		}
		// Metadata must be durable before capture. Do not leave saving paused
		// indefinitely when a lookup/status write prevents the copy starting.
		_, failErr := r.fail(ctx, b, "cannot record capture metadata: "+err.Error())
		return ctrl.Result{RequeueAfter: time.Second}, failErr
	}
	return ctrl.Result{}, nil
}

// Return only the originally bound GameServer. A foreign owner means this
// Backup has no authority to call save-on or clear that owner's guard.
func (r *BackupReconciler) ownedBackupTarget(ctx context.Context, b *gameplanev1alpha1.Backup) (*gameplanev1alpha1.GameServer, error) {
	var pin backupIdentity
	var pinErr error
	if value := b.Annotations[backupTargetAnnotation]; value != "" {
		pin, pinErr = parseBackupIdentity(value)
		if pinErr == nil && pin.Name != b.Spec.ServerRef.Name {
			if gs, err := r.backupOwnerAt(ctx, b, pin.Name, pin.UID); err != nil || gs != nil {
				return gs, err
			}
		}
	}
	// A Backup writer could previously remove or change the pin. Recover
	// only with the shared owner's exact Backup and GameServer UIDs.
	if name := b.Spec.ServerRef.Name; name != "" {
		if gs, err := r.backupOwnerAt(ctx, b, name, pin.UID); err != nil || gs != nil {
			return gs, err
		}
	}
	return nil, pinErr
}

func (r *BackupReconciler) backupOwnerAt(ctx context.Context, b *gameplanev1alpha1.Backup, name string, pinnedUID types.UID) (*gameplanev1alpha1.GameServer, error) {
	var gs gameplanev1alpha1.GameServer
	err := r.backupAPIReader().Get(ctx, types.NamespacedName{Namespace: b.Namespace, Name: name}, &gs)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if value := gs.Annotations[lifecycleOperationAnnotation]; value != "" {
		op, err := parseLifecycleOperation(value)
		if err != nil {
			return nil, err
		}
		if sameLifecycleOwner(op.lifecycleIdentity, backupLifecycleIdentity(&gs, b, false)) {
			return &gs, nil
		}
	} else if pinnedUID != "" && gs.UID == pinnedUID && gs.Annotations[backupGuardAnnotation] == backupIdentityJSON(b.Name, b.UID) {
		return &gs, nil
	}
	return nil, nil
}

func (r *BackupReconciler) releaseBackupTarget(ctx context.Context, b *gameplanev1alpha1.Backup) error {
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil || gs == nil {
		return err
	}
	op, _, err := lifecycleOwner(gs)
	if err != nil {
		return err
	}
	if op.StoppedBackup != nil {
		ready, err := stoppedBackupCleanup(ctx, r.Client, r.backupAPIReader(), gs, op.StoppedBackup)
		if err != nil {
			_ = recoveryIntervention(ctx, r.Client, gs, err.Error())
			return err
		}
		if !ready {
			return fmt.Errorf("waiting for stopped source and workers to drain before recovery release")
		}
		delete(gs.Annotations, stopRequestedAtAnnotation)
		reason, message := "UserIntentPreserved", "Cleanup completed; current suspend, idle and restart intent is preserved."
		if stoppedBackupMayResume(gs, op.StoppedBackup) {
			reason, message = "RestartPermitted", "Workers and original source drained; the admitted running intent permits normal startup."
		}
		b.Status.Conditions = upsertCondition(b.Status.Conditions, metav1.Condition{Type: "Recovery", Status: metav1.ConditionTrue, Reason: reason, Message: message, ObservedGeneration: b.Generation})
		if err := r.Status().Update(ctx, b); err != nil {
			return err
		}
	}
	if err := clearLifecycleOperation(ctx, r.Client, r.backupAPIReader(), gs, backupLifecycleIdentity(gs, b, false)); err != nil {
		return err
	}
	delete(gs.Annotations, backupGuardAnnotation)
	delete(gs.Annotations, backupRecoveryLineageAnnotation)
	return r.Update(ctx, gs)
}

// Foreground cancellation plus live pod inspection prevents releasing the
// world while a deleting/failed Job still has a restic worker mounted. The
// UID label keeps orphaned workers visible even after their Job disappears.
func (r *BackupReconciler) backupWorkersLive(ctx context.Context, namespace string, id backupIdentity, cancel bool) (bool, error) {
	parent := &gameplanev1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: id.Name, Namespace: namespace, UID: id.UID}}
	if cancel {
		// Recovery can run after the Backup disappeared. The immutable owner
		// UID still identifies its gate, so revoke it before touching workers.
		if err := r.revokeBackupStart(ctx, parent); err != nil {
			return true, err
		}
	}
	var jobs batchv1.JobList
	if err := r.backupAPIReader().List(ctx, &jobs, client.InNamespace(namespace)); err != nil {
		return false, err
	}
	jobUIDs := make(map[types.UID]bool)
	busy := false
	for i := range jobs.Items {
		job := &jobs.Items[i]
		owner := metav1.GetControllerOf(job)
		// Only the copy Job, never the repository forget Job.
		if job.Name != backupJobName(id.Name) || owner == nil || owner.Kind != "Backup" || owner.UID != id.UID {
			continue
		}
		jobUIDs[job.UID] = true
		finished := job.Status.Succeeded > 0 || jobPermanentlyFailed(job)
		if !finished || job.Status.Active > 0 || !job.DeletionTimestamp.IsZero() {
			busy = true
			if cancel && hasSoleController(job, parent, "Backup") && job.DeletionTimestamp.IsZero() {
				policy := metav1.DeletePropagationForeground
				uid := job.UID
				if err := r.Delete(ctx, job, &client.DeleteOptions{PropagationPolicy: &policy, Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &job.ResourceVersion}}); err != nil && !apierrors.IsNotFound(err) {
					return true, err
				}
			}
		}
	}
	var pods corev1.PodList
	if err := r.backupAPIReader().List(ctx, &pods, client.InNamespace(namespace)); err != nil {
		return false, err
	}
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		owned := (id.UID != "" && pod.Labels[backupUIDLabel] == string(id.UID)) || (owner != nil && owner.Kind == "Job" && jobUIDs[owner.UID])
		live := !pod.DeletionTimestamp.IsZero() || (pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed)
		if owned && live {
			busy = true
		}
	}
	if busy {
		return true, nil
	}
	return r.backupSnapshotCopyLive(ctx, namespace, id, cancel)
}

// Normal captures remain live until ready/error. Cancellation first invalidates
// the Backup; orphan recovery marks its UID-bound snapshot invalid before
// save-on, since no surviving Backup can expose it as a restorable capture.
func (r *BackupReconciler) backupSnapshotCopyLive(ctx context.Context, namespace string, id backupIdentity, cancel bool) (bool, error) {
	scheme := r.Scheme
	if scheme == nil {
		scheme = r.Client.Scheme()
	}
	if !scheme.Recognizes(snapshotv1.SchemeGroupVersion.WithKind("VolumeSnapshot")) {
		return false, nil
	}
	var b gameplanev1alpha1.Backup
	err := r.backupAPIReader().Get(ctx, types.NamespacedName{Namespace: namespace, Name: id.Name}, &b)
	if err != nil && !apierrors.IsNotFound(err) {
		return false, err
	}
	if b.UID == id.UID && b.Annotations[backupSnapshotAbortAnnotation] == "true" {
		return false, nil
	}
	var vs snapshotv1.VolumeSnapshot
	err = r.backupAPIReader().Get(ctx, types.NamespacedName{Namespace: namespace, Name: id.Name}, &vs)
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	owner := metav1.GetControllerOf(&vs)
	if owner == nil || owner.Kind != "Backup" || owner.UID != id.UID {
		return false, nil
	}
	parent := &gameplanev1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: id.Name, Namespace: namespace, UID: id.UID}}
	if !hasSoleController(&vs, parent, "Backup") {
		return true, nil
	}
	if cancel {
		if b.UID == id.UID && b.Status.Phase != gameplanev1alpha1.BackupPhaseSucceeded {
			return false, r.recordSnapshotAbort(ctx, &b, "CSI capture cancelled during lifecycle recovery")
		}
		if b.UID != id.UID {
			if vs.Annotations == nil {
				vs.Annotations = map[string]string{}
			}
			if vs.Annotations[backupSnapshotAbortAnnotation] != "true" {
				vs.Annotations[backupSnapshotAbortAnnotation] = "true"
				if err := r.Update(ctx, &vs); err != nil {
					return true, err
				}
			}
			uid := vs.UID
			if uid != "" && vs.DeletionTimestamp.IsZero() {
				if err := r.Delete(ctx, &vs, &client.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &vs.ResourceVersion}}); err != nil && !apierrors.IsNotFound(err) {
					ctrl.LoggerFrom(ctx).Error(err, "orphaned aborted snapshot requires reclamation", "snapshot", client.ObjectKeyFromObject(&vs), "uid", uid)
				}
			}
			return false, nil
		}
	}
	if vs.Status != nil && ((vs.Status.ReadyToUse != nil && *vs.Status.ReadyToUse) || (vs.Status.Error != nil && vs.Status.Error.Message != nil)) {
		return false, nil
	}
	return true, nil
}
