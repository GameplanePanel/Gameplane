package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	ctrl "sigs.k8s.io/controller-runtime"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// annoRestoreCreatedBy marks a GameServer that a volume-snapshot Restore
// provisioned, so a re-running restore re-finds its own server instead of
// mistaking it for a pre-existing name collision. The new server is
// intentionally NOT owner-referenced by the Restore (it must outlive it),
// so this annotation is how the controller tracks it.
const annoRestoreCreatedBy = "restore.gameplane.local/created-by"

// errRefNotOwned marks the one reference-handling failure that is terminal
// for a Restore: an object the restore would copy (or overwrite) is not
// owned by the expected GameServer. Every other error is transient (stale
// cache, write conflict, API hiccup) and is returned so the Restore is
// requeued instead of failed.
var errRefNotOwned = errors.New("reference not owned")

// Constants for volume-snapshot restore reference handling.
const (
	// VolumeSnapshotRestoreDeadline is the maximum time a restore waits for
	// a restored server to reach Running phase.
	VolumeSnapshotRestoreDeadline = 10 * time.Minute

	// maxObjectNameLength is the maximum length for Kubernetes object names.
	maxObjectNameLength = 253

	// secretRefKind and configMapRefKind are the GVK kinds for reference validation.
	secretRefKind    = "Secret"
	configMapRefKind = "ConfigMap"
)

// reconcileVolumeSnapshotRestore restores a volume-snapshot Backup by
// standing up a brand-new GameServer whose data PVC is seeded from the CSI
// snapshot (GameServer.spec.storage.dataSource → reconcilePVC). The original
// server is never touched. The new server's spec is copied from the original
// (which must still exist to source the spec).
func (r *RestoreReconciler) reconcileVolumeSnapshotRestore(
	ctx context.Context, rs *gameplanev1alpha1.Restore, src *gameplanev1alpha1.Backup,
) (ctrl.Result, error) {
	// The snapshot must have actually bound or the new PVC can't be seeded.
	if src.Status.VolumeSnapshotContentName == "" {
		return r.fail(ctx, rs, fmt.Sprintf(
			"source backup %q has no bound VolumeSnapshot", rs.Spec.BackupRef.Name))
	}

	newKey := types.NamespacedName{Name: rs.Spec.ServerRef.Name, Namespace: rs.Namespace}
	var newGS gameplanev1alpha1.GameServer
	err := r.apiReader().Get(ctx, newKey, &newGS)
	switch {
	case err == nil:
		if !matchesAccessPin(rs.Annotations, accessServerUID, &newGS) {
			return r.fail(ctx, rs, "authorized destination server was replaced")
		}
		// A server with the target name exists. If we created it, wait for
		// it to come up; otherwise it's a collision — volume-snapshot
		// restores must create a fresh server, never overwrite one.
		if newGS.Annotations[annoRestoreCreatedBy] != rs.Name ||
			newGS.Annotations[restoreGuardAnnotation] != restoreIdentityJSON(rs.Name, rs.UID) {
			return r.fail(ctx, rs, fmt.Sprintf(
				"target server %q already exists; volume-snapshot restores create a new server",
				rs.Spec.ServerRef.Name))
		}
		if pinned := rs.Annotations[restoreTargetAnnotation]; pinned != "" && pinned != restoreIdentityJSON(newGS.Name, newGS.UID) {
			return r.fail(ctx, rs, fmt.Sprintf("CSI restore target %s (UID %s) replaced recorded server %s", newKey, newGS.UID, pinned))
		}
		if err := r.checkSnapshotPlan(ctx, rs, &newGS); err != nil {
			return r.failOrRequeue(ctx, rs, err)
		}
		if _, err := r.observeSnapshotClaim(ctx, rs, &newGS); err != nil {
			return r.failOrRequeue(ctx, rs, err)
		}
		ready, err := r.prepareSnapshotRestoreTarget(ctx, rs, &newGS)
		if errors.Is(err, errLifecycleGenerationChanged) {
			return r.fail(ctx, rs, err.Error())
		}
		if err != nil {
			return r.failOrRequeue(ctx, rs, err)
		}
		if !ready {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
		}
		return r.awaitRestoredServer(ctx, rs, src, &newGS)
	case !apierrors.IsNotFound(err):
		return ctrl.Result{}, err
	}

	if pinned := rs.Annotations[restoreTargetAnnotation]; pinned != "" {
		if rs.Status.StartTime != nil && time.Since(rs.Status.StartTime.Time) > VolumeSnapshotRestoreDeadline {
			return r.fail(ctx, rs, fmt.Sprintf("recorded CSI restore target %s is missing", pinned))
		}
		return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
	}
	claim, err := readSnapshotTargetClaim(ctx, r.apiReader(), newKey)
	if err != nil {
		return r.failOrRequeue(ctx, rs, err)
	}
	if claim != nil {
		// A concurrent reconcile may have created and bound our target since
		// the first read. Let the existing-server path verify both identities.
		err := r.apiReader().Get(ctx, newKey, &newGS)
		if err == nil {
			return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
		}
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		return r.fail(ctx, rs, fmt.Sprintf("target PVC %s (UID %s) already exists; choose a new server name", client.ObjectKeyFromObject(claim), claim.UID))
	}

	// Target doesn't exist yet — build it from the original server's spec.
	var orig gameplanev1alpha1.GameServer
	if err := r.apiReader().Get(ctx, types.NamespacedName{Name: src.Spec.ServerRef.Name, Namespace: rs.Namespace}, &orig); err != nil {
		if apierrors.IsNotFound(err) {
			return r.fail(ctx, rs, fmt.Sprintf(
				"original server %q not found; cannot derive spec for a volume-snapshot restore",
				src.Spec.ServerRef.Name))
		}
		return ctrl.Result{}, err
	}
	if !matchesAccessPin(rs.Annotations, accessSourceServerUID, &orig) {
		return r.fail(ctx, rs, "authorized CSI source server was replaced")
	}

	if _, reviewed := rs.Annotations[accessSourceServerUID]; reviewed {
		if rs.Annotations[accessSnapshotUID] == "" || rs.Annotations[accessBackupUID] == "" || !matchesAccessPin(rs.Annotations, accessBackupUID, src) {
			return r.fail(ctx, rs, "authorized snapshot source changed")
		}
		if err := validateBackupSnapshotSource(ctx, r.apiReader(), rs.Namespace, rs.Status.SnapshotID, rs.Annotations); err != nil {
			return r.failOrRequeue(ctx, rs, err)
		}
	}

	created := &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{
			Name:      rs.Spec.ServerRef.Name,
			Namespace: rs.Namespace,
			Annotations: map[string]string{
				annoRestoreCreatedBy:      rs.Name,
				restoreSnapshotAnnotation: rs.Status.SnapshotID,
				// Reserve the target atomically with creation. Once its UID is
				// assigned, bind the full shared owner before permitting startup.
				restoreGuardAnnotation: restoreIdentityJSON(rs.Name, rs.UID),
			},
		},
	}
	orig.Spec.DeepCopyInto(&created.Spec)
	if err := prepareSnapshotCopy(rs, created); err != nil {
		return r.failOrRequeue(ctx, rs, err)
	}
	created.Spec.Suspend = false
	if created.Spec.Storage == nil {
		created.Spec.Storage = &gameplanev1alpha1.GameStorageSpec{}
	}
	// Keep the copy on the source's storage, even if the source took a default
	// that has changed since.
	class, err := dataVolumeStorageClass(ctx, r.apiReader(), &orig)
	if err != nil {
		return r.failOrRequeue(ctx, rs, err)
	}
	if class != "" {
		created.Spec.Storage.StorageClassName = &class
	}
	created.Spec.Storage.DataSource = &gameplanev1alpha1.GameDataSource{
		Kind: "VolumeSnapshot",
		Name: rs.Status.SnapshotID,
	}
	contentPlan, err := snapshotContentPlan(rs, created)
	if err != nil {
		return r.failOrRequeue(ctx, rs, err)
	}
	// Record StartTime before planning so the restore deadline also bounds
	// the pre-Create path: a referenced object that stays missing requeues
	// (it may just not be cached yet) and must not do so forever.
	if rs.Status.StartTime == nil {
		now := metav1.Now()
		rs.Status.StartTime = &now
		if err := r.Status().Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Preserve the source's effective template before creating a target. A
	// durable Restore-owned copy survives source adoption/deletion and retries;
	// the target receives its own immutable copy before InitialStartup.
	if err := r.planRestoredTemplate(ctx, rs, &orig, created); err != nil {
		if errors.Is(err, errLifecycleGenerationChanged) {
			return r.fail(ctx, rs, err.Error())
		}
		return r.failOrRequeue(ctx, rs, err)
	}

	// Plan references only after removing source environment overrides.
	// The original metadata still determines ownership of every copy.
	inputs := orig
	inputs.Spec.Env = created.Spec.Env
	copies, err := r.planOwnedRefCopies(ctx, &inputs, created)
	if err != nil {
		return r.failOrRequeue(ctx, rs, err)
	}
	rewriteRefs(&created.Spec, copies)

	// Persist the copy plan on the Restore now, before creating anything.
	// ensureOwnedRefCopies below can fail transiently (e.g. a write
	// conflict), and awaitRestoredServer's later passes must be able to
	// re-ensure exactly this plan (ensureOwnedRefCopies) instead of
	// falling back to a read-only check that can never recreate a missing
	// copy — persisting only after ensureOwnedRefCopies succeeds would
	// leave that fallback as the only path on a restore whose very first
	// copy attempt failed transiently.
	copiesJSON, err := json.Marshal(copies)
	if err != nil {
		return r.failOrRequeue(ctx, rs, fmt.Errorf("marshal copy plan: %w", err))
	}
	// client.MergeFrom snapshots its argument by reference, not by value,
	// so the "before" snapshot must be taken before rs is mutated below —
	// otherwise the computed merge patch is empty and the write is a no-op.
	rsBeforePatch := rs.DeepCopy()
	if rs.Annotations == nil {
		rs.Annotations = make(map[string]string)
	}
	rs.Annotations["restore.gameplane.local/copy-plan"] = string(copiesJSON)
	if _, reviewed := rs.Annotations[accessSourceServerUID]; reviewed {
		digest, err := snapshotInputDigest(created, copies)
		if err != nil {
			return r.failOrRequeue(ctx, rs, err)
		}
		if digest != "" {
			rs.Annotations[restoreInputPlan] = digest
		}
	}
	if contentPlan != "" {
		rs.Annotations[restoreContentPlan] = contentPlan
	}
	if err := r.Patch(ctx, rs, client.MergeFromWithOptions(rsBeforePatch, client.MergeFromWithOptimisticLock{})); err != nil {
		return r.failOrRequeue(ctx, rs, fmt.Errorf("update restore copy plan: %w", err))
	}
	// Deletion immediately after Create must still discover and clean the
	// atomically guarded target, even before its UID can be recorded.
	if !controllerutil.ContainsFinalizer(rs, restoreCleanupFinalizer) {
		controllerutil.AddFinalizer(rs, restoreCleanupFinalizer)
		if err := r.Update(ctx, rs); err != nil {
			return ctrl.Result{}, err
		}
	}

	if err := r.Create(ctx, created); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// Lost a create race; the next pass finds it via the annotation.
			return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
		}
		// Route non-AlreadyExists errors through the same deadline-aware path
		// used for reference-copy failures. This ensures transient errors do not
		// cause indefinite requeuing past the deadline.
		return r.failOrRequeue(ctx, rs, err)
	}
	if _, err := r.bindRestoreTarget(ctx, rs, created); err != nil {
		return ctrl.Result{}, err
	}

	// Make the copies now that the restored server has a UID. A transient
	// error here requeues; the next pass finds the server via the
	// annotation and re-ensures the persisted plan in awaitRestoredServer.
	if err := r.ensureOwnedRefCopies(ctx, &orig, created, copies); err != nil {
		return r.failOrRequeue(ctx, rs, err)
	}

	return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}

// ensureRestoredRefsFromSpec validates that every Secret/ConfigMap referenced
// by the restored server's spec still exists and is owned, without creating new copies.
// It reads through the uncached APIReader, so a NotFound means the object is
// really gone rather than not yet in the informer cache.
func (r *RestoreReconciler) ensureRestoredRefsFromSpec(
	ctx context.Context, restored *gameplanev1alpha1.GameServer,
) error {
	return r.validateRestoredRefs(ctx, restored, false)
}

func (r *RestoreReconciler) validateRestoredRefs(ctx context.Context, restored *gameplanev1alpha1.GameServer, retryMissing bool) error {
	refs, err := r.snapshotCopyRefs(ctx, restored, restored.Spec)
	if err != nil {
		return err
	}
	for _, ref := range refs {
		_, owned, err := r.ownershipOfRef(ctx, restored, restored, ref)
		if err != nil {
			if !retryMissing && apierrors.IsNotFound(err) {
				return fmt.Errorf("referenced %s %q not found: %w", ref.kind, ref.name, errRefNotOwned)
			}
			return fmt.Errorf("check referenced %s %q: %w", ref.kind, ref.name, err)
		}
		if !owned {
			return fmt.Errorf("referenced %s %q not owned by restored server: %w", ref.kind, ref.name, errRefNotOwned)
		}
	}
	return nil
}

func (r *RestoreReconciler) prepareSnapshotRestoreTarget(ctx context.Context, rs *gameplanev1alpha1.Restore, gs *gameplanev1alpha1.GameServer) (bool, error) {
	changed, err := r.bindRestoreTarget(ctx, rs, gs)
	if err != nil {
		return false, err
	}
	if changed {
		return false, nil
	}
	target, err := parseRestoreIdentity(rs.Annotations[restoreTargetAnnotation])
	if err != nil {
		return false, err
	}
	if target.UID != gs.UID || target.Name != gs.Name {
		return false, fmt.Errorf("CSI restore target changed identity")
	}
	if gs.Annotations[restoreGuardAnnotation] != restoreIdentityJSON(rs.Name, rs.UID) {
		return false, fmt.Errorf("CSI restore target belongs to another Restore")
	}
	_, reviewed := rs.Annotations[accessSourceServerUID]
	_, pinned := gs.Annotations[effectiveTemplateAnnotation]
	if reviewed || !pinned && gs.Annotations[restoreTemplateAnnotation] != "" {
		if err := r.copyRestoredTemplate(ctx, rs, gs); err != nil {
			return false, err
		}
		if !pinned {
			return false, nil
		}
	}
	want := restoreLifecycleIdentity(gs, rs)
	want.InitialStartup = true
	return claimLifecycleOperation(ctx, r.Client, r.apiReader(), gs, want, r.OperationQuiescer)
}

// awaitRestoredServer drives the Restore to a terminal phase based on the
// newly-provisioned server: Running (with its references copied) →
// Succeeded, Failed → Failed, otherwise keep polling while it starts up
// (with a deadline).
func (r *RestoreReconciler) awaitRestoredServer(
	ctx context.Context, rs *gameplanev1alpha1.Restore, src *gameplanev1alpha1.Backup, gs *gameplanev1alpha1.GameServer,
) (ctrl.Result, error) {
	// Re-ensure owned references are copied on every pass. The original
	// server is named by the source Backup's ServerRef, not by
	// rs.Spec.BackupRef.Name (the Backup CR's own name). An ownership
	// refusal is terminal and returned immediately; any other error is
	// transient and must NOT return early here, or a restore stuck on a
	// retryable copy error would never reach the deadline check below and
	// could run past the documented limit.
	var refsErr error
	orig := &gameplanev1alpha1.GameServer{}
	err := r.apiReader().Get(ctx, types.NamespacedName{Name: src.Spec.ServerRef.Name, Namespace: rs.Namespace}, orig)
	if err == nil {
		if !matchesAccessPin(rs.Annotations, accessSourceServerUID, orig) {
			return r.fail(ctx, rs, "authorized CSI reference source was replaced")
		}
		// Original server exists: re-ensure only the persisted copy plan,
		// not the original's current spec (which may have changed).
		// A missing or replaced copy is recreated only if its source still exists
		// and is owned; a changed or no-longer-matching source is treated as transient.
		var plannedCopies []refCopy
		if planJSON := rs.Annotations["restore.gameplane.local/copy-plan"]; planJSON != "" {
			if err := json.Unmarshal([]byte(planJSON), &plannedCopies); err != nil {
				return r.fail(ctx, rs, "invalid snapshot reference copy plan")
			}
			refsErr = r.ensureOwnedRefCopies(ctx, orig, gs, plannedCopies)
		} else {
			// Fallback if plan was not persisted: use restored server's own spec
			refsErr = r.ensureRestoredRefsFromSpec(ctx, gs)
		}
	} else if apierrors.IsNotFound(err) {
		// The source can be deleted after the copies were made. Only
		// validate references used by the target. A missing copy can
		// appear while the target is starting.
		refsErr = r.validateRestoredRefs(ctx, gs, true)
	} else {
		// Any other Get error is transient: set refsErr but do not return early.
		refsErr = fmt.Errorf("get original GameServer %s: %w", src.Spec.ServerRef.Name, err)
	}
	if refsErr != nil && errors.Is(refsErr, errRefNotOwned) {
		return r.fail(ctx, rs, refsErr.Error())
	}

	if gs.Status.Phase == gameplanev1alpha1.GameServerPhaseFailed {
		return r.fail(ctx, rs, fmt.Sprintf("restored server %q failed to start", gs.Name))
	}
	if gs.Status.Phase == gameplanev1alpha1.GameServerPhaseRunning {
		// Always check the restored server's own references, regardless of original state.
		// (Original's spec may have changed, so we validate only what the restored server actually uses.)
		// Read through the uncached APIReader: ensureOwnedRefCopies may have
		// just recreated a copy the informer cache has not seen yet, and a
		// cached NotFound here would fail the Restore permanently.
		finalRefsErr := r.ensureRestoredRefsFromSpec(ctx, gs)
		if finalRefsErr != nil && errors.Is(finalRefsErr, errRefNotOwned) {
			return r.fail(ctx, rs, finalRefsErr.Error())
		}
		if finalRefsErr == nil && refsErr == nil {
			claim, err := r.observeSnapshotClaim(ctx, rs, gs)
			if err != nil {
				return r.failOrRequeue(ctx, rs, err)
			}
			if claim == nil || claim.Status.Phase != corev1.ClaimBound || claim.Spec.VolumeName == "" {
				if rs.Status.StartTime != nil && time.Since(rs.Status.StartTime.Time) > VolumeSnapshotRestoreDeadline {
					return r.fail(ctx, rs, fmt.Sprintf("target PVC %s/%s-data did not bind before the restore deadline", gs.Namespace, gs.Name))
				}
				return ctrl.Result{RequeueAfter: reconcileRetryInterval}, nil
			}
			now := metav1.Now()
			rs.Status.Phase = gameplanev1alpha1.RestorePhaseSucceeded
			if rs.Status.CompletionTime == nil {
				rs.Status.CompletionTime = &now
			}
			rs.Status.Conditions = upsertCondition(rs.Status.Conditions, metav1.Condition{
				Type:               "Completed",
				Status:             metav1.ConditionTrue,
				Reason:             "Succeeded",
				Message:            fmt.Sprintf("PVC %s (UID %s) bound to %s from VolumeSnapshot %s", client.ObjectKeyFromObject(claim), claim.UID, claim.Spec.VolumeName, rs.Status.SnapshotID),
				ObservedGeneration: rs.Generation,
			})
			if err := r.Status().Update(ctx, rs); err != nil {
				return ctrl.Result{}, err
			}
			return ctrl.Result{}, nil
		}
	}

	// Fail once the deadline has passed, but only while the server is still starting.
	// A Running server with transient copy errors should not be failed by deadline.
	if gs.Status.Phase != gameplanev1alpha1.GameServerPhaseRunning {
		if rs.Status.StartTime == nil {
			now := metav1.Now()
			rs.Status.StartTime = &now
			if err := r.Status().Update(ctx, rs); err != nil {
				return ctrl.Result{}, err
			}
		}
		if time.Since(rs.Status.StartTime.Time) > VolumeSnapshotRestoreDeadline {
			return r.fail(ctx, rs, fmt.Sprintf(
				"restore did not complete within %v; restored server %q phase is %s",
				VolumeSnapshotRestoreDeadline, gs.Name, gs.Status.Phase))
		}
	}
	if refsErr != nil {
		return ctrl.Result{}, refsErr
	}
	return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
}

// refCopy describes a single reference to copy from the original server to
// the restored server. Its fields are exported (with json tags) because a
// []refCopy is round-tripped through JSON: it's marshaled into the Restore's
// "restore.gameplane.local/copy-plan" annotation and unmarshaled back out of
// it on later reconcile passes (see reconcileVolumeSnapshotRestore and
// awaitRestoredServer). encoding/json only sees exported fields, so
// unexported fields here would silently round-trip as zero values.
type refCopy struct {
	Kind     string `json:"kind"` // "Secret" or "ConfigMap"
	OrigName string `json:"origName"`
	OrigUID  string `json:"origUid,omitempty"`
	CopyName string `json:"copyName"`
}

// planOwnedRefCopies traverses the original server's spec and returns a list of
// references that must be copied, along with their new names. It validates that
// the original server owns each referenced object.
func (r *RestoreReconciler) planOwnedRefCopies(
	ctx context.Context, orig, restored *gameplanev1alpha1.GameServer,
) ([]refCopy, error) {
	refs, err := r.snapshotCopyRefs(ctx, restored, orig.Spec)
	if err != nil {
		return nil, err
	}
	var copies []refCopy
	seen := make(map[refItem]bool)
	for _, ref := range refs {
		uid, owned, err := r.ownershipOfRef(ctx, orig, restored, ref)
		if err != nil {
			return nil, fmt.Errorf("check ownership of %s %q: %w", ref.kind, ref.name, err)
		}
		if !owned {
			return nil, fmt.Errorf("original server does not own %s %q: %w", ref.kind, ref.name, errRefNotOwned)
		}
		dst := refItem{kind: ref.kind, name: restoredRefName(restored.Name, ref.name)}
		if seen[dst] || aliasesDestination(restored, dst) {
			return nil, fmt.Errorf("ambiguous snapshot copy name %q: %w", dst.name, errRefNotOwned)
		}
		seen[dst] = true
		copies = append(copies, refCopy{Kind: ref.kind, OrigName: ref.name, OrigUID: uid, CopyName: dst.name})
	}
	return copies, nil
}

// ensureOwnedRefCopies creates or updates the planned copies. Each copy is
// created as a new Secret or ConfigMap, controller-owned by the restored server.
// If an object that the restored server does not control (controller
// OwnerReference) already exists under the copy name, the restore fails.
func (r *RestoreReconciler) ensureOwnedRefCopies(
	ctx context.Context, orig, restored *gameplanev1alpha1.GameServer, copies []refCopy,
) error {
	for _, cp := range copies {
		if cp.OrigName == "" || cp.CopyName == "" || reviewedInputs(restored) && cp.OrigUID == "" ||
			aliasesDestination(restored, refItem{kind: cp.Kind, name: cp.OrigName}) || aliasesDestination(restored, refItem{kind: cp.Kind, name: cp.CopyName}) {
			return fmt.Errorf("invalid snapshot reference copy: %w", errRefNotOwned)
		}
		switch cp.Kind {
		case secretRefKind:
			dst := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: cp.CopyName, Namespace: restored.Namespace},
			}
			_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dst, func() error {
				if dst.UID != "" || dst.ResourceVersion != "" || !dst.CreationTimestamp.IsZero() {
					// Object exists. Verify the live API-server object is controlled by the restored server.
					// Re-fetch through the uncached APIReader: dst above was
					// populated by CreateOrUpdate's own cache-backed Get, so
					// re-reading through r.Client here would just observe the
					// same stale cache entry and could never catch a copy
					// that was deleted and replaced before the informer
					// cache caught up.
					live := &corev1.Secret{}
					if err := r.apiReader().Get(ctx, types.NamespacedName{Name: cp.CopyName, Namespace: restored.Namespace}, live); err != nil {
						return fmt.Errorf("re-verify live Secret %q: %w", cp.CopyName, err)
					}
					// Compare UIDs: the live object must be the same one the cache saw, and it must be controlled.
					if live.UID != dst.UID || !metav1.IsControlledBy(live, restored) || !eligibleSnapshotSecret(live, restored, restored) {
						return fmt.Errorf("secret %q is not controlled by the restored server or was replaced: %w", cp.CopyName, errRefNotOwned)
					}
					// Owned copy exists and verified live, skip update.
					return nil
				}
				// New copy only: read the source now. An existing copy that
				// passed the live check above is accepted without consulting
				// the source, so a later edit, deletion or replacement of the
				// original's Secret cannot stall or fail a restore whose copy
				// is already made.
				src := &corev1.Secret{}
				if err := r.apiReader().Get(ctx, types.NamespacedName{Name: cp.OrigName, Namespace: orig.Namespace}, src); err != nil {
					return fmt.Errorf("read source Secret %q: %w", cp.OrigName, err)
				}
				// Re-verify ownership at copy time: planning may have run a
				// pass ago, and the named Secret could have been replaced with
				// an unowned object at the same name since.
				if cp.OrigUID != "" && string(src.UID) != cp.OrigUID || !eligibleSnapshotSecret(src, orig, restored) {
					return fmt.Errorf("source Secret %q is not owned by original server %q: %w", cp.OrigName, orig.Name, errRefNotOwned)
				}
				dst.Type = src.Type
				dst.Data = src.Data
				return controllerutil.SetControllerReference(restored, dst, r.Scheme)
			})
			if err != nil {
				return fmt.Errorf("ensure copy Secret %q: %w", cp.CopyName, err)
			}

		case configMapRefKind:
			dst := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: cp.CopyName, Namespace: restored.Namespace},
			}
			_, err := controllerutil.CreateOrUpdate(ctx, r.Client, dst, func() error {
				if dst.UID != "" || dst.ResourceVersion != "" || !dst.CreationTimestamp.IsZero() {
					// Object exists. Verify the live API-server object is controlled by the restored server.
					// Re-fetch through the uncached APIReader: dst above was
					// populated by CreateOrUpdate's own cache-backed Get, so
					// re-reading through r.Client here would just observe the
					// same stale cache entry and could never catch a copy
					// that was deleted and replaced before the informer
					// cache caught up.
					live := &corev1.ConfigMap{}
					if err := r.apiReader().Get(ctx, types.NamespacedName{Name: cp.CopyName, Namespace: restored.Namespace}, live); err != nil {
						return fmt.Errorf("re-verify live ConfigMap %q: %w", cp.CopyName, err)
					}
					// Compare UIDs: the live object must be the same one the cache saw, and it must be controlled.
					if live.UID != dst.UID || !metav1.IsControlledBy(live, restored) || !isServerOwnedConfigMap(live, restored) {
						return fmt.Errorf("configmap %q is not controlled by the restored server or was replaced: %w", cp.CopyName, errRefNotOwned)
					}
					// Owned copy exists and verified live, skip update.
					return nil
				}
				// New copy only: read the source now (see the Secret case).
				src := &corev1.ConfigMap{}
				if err := r.apiReader().Get(ctx, types.NamespacedName{Name: cp.OrigName, Namespace: orig.Namespace}, src); err != nil {
					return fmt.Errorf("read source ConfigMap %q: %w", cp.OrigName, err)
				}
				// Re-verify ownership at copy time: planning may have run a
				// pass ago, and the named ConfigMap could have been replaced
				// with an unowned object at the same name since.
				if cp.OrigUID != "" && string(src.UID) != cp.OrigUID || !isServerOwnedConfigMap(src, orig) {
					return fmt.Errorf("source ConfigMap %q is not owned by original server %q: %w", cp.OrigName, orig.Name, errRefNotOwned)
				}
				dst.Data = src.Data
				dst.BinaryData = src.BinaryData
				return controllerutil.SetControllerReference(restored, dst, r.Scheme)
			})
			if err != nil {
				return fmt.Errorf("ensure copy ConfigMap %q: %w", cp.CopyName, err)
			}
		default:
			return fmt.Errorf("unknown snapshot reference kind: %w", errRefNotOwned)
		}
	}

	return nil
}

// Use the original name for each lookup. A copy can itself have the
// same name as a different source reference.
func rewriteRefs(spec *gameplanev1alpha1.GameServerSpec, copies []refCopy) {
	names := make(map[refItem]string, len(copies))
	for _, cp := range copies {
		names[refItem{kind: cp.Kind, name: cp.OrigName}] = cp.CopyName
	}
	visitSpecRefs(spec, func(kind string, name *string) {
		if dst, ok := names[refItem{kind: kind, name: *name}]; ok {
			*name = dst
		}
	})
}

// failOrRequeue marks the Restore Failed for an ownership refusal, which no
// retry can fix, and for any other error once the restore deadline (counted
// from rs.Status.StartTime) has passed. Any other error is returned so the
// controller requeues the Restore with backoff.
func (r *RestoreReconciler) failOrRequeue(
	ctx context.Context, rs *gameplanev1alpha1.Restore, err error,
) (ctrl.Result, error) {
	if errors.Is(err, errRefNotOwned) || errors.Is(err, errSnapshotClaimConflict) {
		return r.fail(ctx, rs, err.Error())
	}
	if rs.Status.StartTime != nil && time.Since(rs.Status.StartTime.Time) > VolumeSnapshotRestoreDeadline {
		return r.fail(ctx, rs, fmt.Sprintf(
			"restore did not complete within %v: %v", VolumeSnapshotRestoreDeadline, err))
	}
	return ctrl.Result{}, err
}

// Look up the current owner directly. Callers distinguish a missing
// source that can still appear from a reference owned by another server.
func (r *RestoreReconciler) ownershipOfRef(
	ctx context.Context, gs, target *gameplanev1alpha1.GameServer, ref refItem,
) (string, bool, error) {
	key := types.NamespacedName{Name: ref.name, Namespace: gs.Namespace}
	var obj client.Object
	switch ref.kind {
	case secretRefKind:
		obj = &corev1.Secret{}
	case configMapRefKind:
		obj = &corev1.ConfigMap{}
	default:
		return "", false, fmt.Errorf("unsupported reference kind %q", ref.kind)
	}
	if err := r.apiReader().Get(ctx, key, obj); err != nil {
		return "", false, err
	}
	if client.ObjectKeyFromObject(obj) != key || gs.Namespace != target.Namespace {
		return "", false, nil
	}
	var uid string
	if reviewedInputs(target) {
		uid = string(obj.GetUID())
		if uid == "" {
			return "", false, nil
		}
	}
	if sec, ok := obj.(*corev1.Secret); ok {
		return uid, eligibleSnapshotSecret(sec, gs, target), nil
	}
	return uid, ownedServerInput(obj, gs), nil
}

// restoredRefName generates a new name for a copied reference, unique to the restored server.
func restoredRefName(restoredServerName, origRefName string) string {
	// Use the format: <truncated-server>-<digest-of-server-and-original>
	// to ensure uniqueness and keep the name under the 253-character limit.
	// Hash both the server name and original ref name to avoid collisions
	// when two servers share an identical prefix and reference the same source.
	combinedHash := fmt.Sprintf("%012x", hashString(restoredServerName+"/"+origRefName))[:12]
	candidate := fmt.Sprintf("%s-ref-%s", restoredServerName, combinedHash)
	if len(candidate) > maxObjectNameLength {
		// Truncate the server name if needed, but keep the hash independent
		// of the truncated length to avoid collisions across different truncations.
		available := maxObjectNameLength - len("-ref-") - 12
		if available < 1 {
			available = 1
		}
		candidate = fmt.Sprintf("%s-ref-%s",
			restoredServerName[:available],
			combinedHash)
	}
	return strings.ToLower(candidate)
}

// hashString returns a FNV-1a hash of a string for use in name generation.
// It's not cryptographic, just for deterministic uniqueness.
func hashString(s string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(s))
	return h.Sum64()
}

// refItem describes a single Secret or ConfigMap reference in a spec.
type refItem struct {
	kind string // "Secret" or "ConfigMap"
	name string
}

// extractSpecRefs returns all Secret/ConfigMap references in the spec,
// deduplicating by kind and name. Used by ref-walking logic to enumerate refs.
func extractSpecRefs(spec *gameplanev1alpha1.GameServerSpec) []refItem {
	var refs []refItem
	seen := make(map[refItem]bool)
	visitSpecRefs(spec, func(kind string, name *string) {
		ref := refItem{kind: kind, name: *name}
		if !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	})
	return refs
}

func visitSpecRefs(spec *gameplanev1alpha1.GameServerSpec, visit func(string, *string)) {
	for i := range spec.Env {
		vf := spec.Env[i].ValueFrom
		if vf == nil {
			continue
		}
		if vf.SecretKeyRef != nil {
			visit(secretRefKind, &vf.SecretKeyRef.Name)
		}
		if vf.ConfigMapKeyRef != nil {
			visit(configMapRefKind, &vf.ConfigMapKeyRef.Name)
		}
	}
	if tunnel := spec.Networking.Tunnel; tunnel != nil && tunnel.CredentialsSecretRef != nil {
		visit(secretRefKind, &tunnel.CredentialsSecretRef.Name)
	}
	if p := spec.BackupPolicy; p != nil && p.RepoRef.Name != "" {
		visit(secretRefKind, &p.RepoRef.Name)
	}
}
