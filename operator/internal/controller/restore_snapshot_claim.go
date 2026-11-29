package controller

import (
	"context"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	restoreClaimAnnotation    = "restore.gameplane.local/target-claim"
	restoreSnapshotAnnotation = "restore.gameplane.local/source-snapshot"
)

var errSnapshotClaimConflict = errors.New("CSI restore target PVC conflict")

func readSnapshotTargetClaim(ctx context.Context, reader client.Reader, target client.ObjectKey) (*corev1.PersistentVolumeClaim, error) {
	var claim corev1.PersistentVolumeClaim
	target.Name += "-data"
	if err := reader.Get(ctx, target, &claim); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read target PVC %s: %w", target, err)
	}
	return &claim, nil
}

func snapshotTargetSource(gs *v1.GameServer) (string, error) {
	if gs.Spec.Storage != nil && gs.Spec.Storage.DataSource != nil {
		src := gs.Spec.Storage.DataSource
		// In-flight targets created by an older operator carry only the storage spec.
		pinned := gs.Annotations[restoreSnapshotAnnotation]
		if src.Kind == "VolumeSnapshot" && src.Name != "" && (pinned == "" || pinned == src.Name) {
			return src.Name, nil
		}
	}
	return "", fmt.Errorf("%w: server %s/%s no longer requests its source snapshot", errSnapshotClaimConflict, gs.Namespace, gs.Name)
}

func validateSnapshotTargetClaim(claim *corev1.PersistentVolumeClaim, gs *v1.GameServer, snapshot string) error {
	key := client.ObjectKeyFromObject(claim)
	owner := metav1.GetControllerOf(claim)
	if owner == nil || gs.UID == "" || owner.UID != gs.UID || owner.Name != gs.Name ||
		owner.APIVersion != v1.GroupVersion.String() || owner.Kind != "GameServer" {
		return fmt.Errorf("%w: %s (UID %s) is not controlled by GameServer %s (UID %s)", errSnapshotClaimConflict, key, claim.UID, gs.Name, gs.UID)
	}
	if claim.UID == "" || !claim.DeletionTimestamp.IsZero() || claim.Status.Phase == corev1.ClaimLost {
		return fmt.Errorf("%w: %s (UID %s) is unavailable", errSnapshotClaimConflict, key, claim.UID)
	}
	if snapshot == "" {
		return nil // Outside initial restore, an owned PVC may have been reprovisioned.
	}
	matches := func(group *string, kind, name string) bool {
		return group != nil && *group == "snapshot.storage.k8s.io" && kind == "VolumeSnapshot" && name == snapshot
	}
	src, ref := claim.Spec.DataSource, claim.Spec.DataSourceRef
	if src == nil || !matches(src.APIGroup, src.Kind, src.Name) ||
		(ref != nil && (!matches(ref.APIGroup, ref.Kind, ref.Name) || (ref.Namespace != nil && *ref.Namespace != ""))) {
		return fmt.Errorf("%w: %s (UID %s) was not seeded from VolumeSnapshot %s", errSnapshotClaimConflict, key, claim.UID, snapshot)
	}
	return nil
}

func readOwnedSnapshotClaim(ctx context.Context, reader client.Reader, gs *v1.GameServer, snapshot, pinned string) (*corev1.PersistentVolumeClaim, error) {
	claim, err := readSnapshotTargetClaim(ctx, reader, client.ObjectKeyFromObject(gs))
	if err != nil {
		return nil, err
	}
	if claim == nil {
		if pinned != "" {
			return nil, fmt.Errorf("%w: recorded claim %s is missing", errSnapshotClaimConflict, pinned)
		}
		return nil, nil
	}
	if err := validateSnapshotTargetClaim(claim, gs, snapshot); err != nil {
		return nil, err
	}
	if identity := restoreIdentityJSON(claim.Name, claim.UID); pinned != "" && pinned != identity {
		return nil, fmt.Errorf("%w: recorded claim %s was replaced by %s", errSnapshotClaimConflict, pinned, identity)
	}
	return claim, nil
}

// A later restore may operate on this server too. Only its creating CSI
// Restore pins the identity of the claim being provisioned for initial startup.
func (r *GameServerReconciler) snapshotTargetClaim(ctx context.Context, gs *v1.GameServer) (*corev1.PersistentVolumeClaim, error) {
	reader := r.wipeReader()
	op, held, err := lifecycleOwner(gs)
	if err != nil {
		return nil, err
	}
	var snapshot string
	// New targets retain their snapshot pin through failure cleanup. Targets
	// with only the legacy guard already have an owner, but no InitialStartup
	// flag. Verify the live creating Restore before proceeding in either case.
	legacyCreator := gs.Annotations[lifecycleOperationAnnotation] == "" && op.Kind == "Restore" && op.Name == gs.Annotations[annoRestoreCreatedBy]
	verifyCreator := held && (op.InitialStartup || legacyCreator)
	if gs.Annotations[restoreSnapshotAnnotation] != "" || verifyCreator {
		snapshot, err = snapshotTargetSource(gs)
		if err != nil {
			return nil, err
		}
	}
	var pinned string
	if verifyCreator {
		var rs v1.Restore
		if err := reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Annotations[annoRestoreCreatedBy]}, &rs); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("%w: creating Restore for %s is missing", errSnapshotClaimConflict, gs.Name)
			}
			return nil, fmt.Errorf("read creating Restore: %w", err)
		}
		if !sameLifecycleOwner(op.lifecycleIdentity, restoreLifecycleIdentity(gs, &rs)) || rs.Spec.ServerRef.Name != gs.Name || rs.Status.SnapshotID != snapshot {
			return nil, fmt.Errorf("%w: server %s does not match the creating Restore", errSnapshotClaimConflict, gs.Name)
		}
		if target := rs.Annotations[restoreTargetAnnotation]; target != "" && target != restoreIdentityJSON(gs.Name, gs.UID) {
			return nil, fmt.Errorf("%w: creating Restore is bound to a different target %s", errSnapshotClaimConflict, target)
		}
		if !rs.DeletionTimestamp.IsZero() || rs.Status.Phase == v1.RestorePhaseFailed {
			return nil, fmt.Errorf("%w: initial startup of %s has been canceled", errSnapshotClaimConflict, gs.Name)
		}
		pinned = rs.Annotations[restoreClaimAnnotation]
	}
	return readOwnedSnapshotClaim(ctx, reader, gs, snapshot, pinned)
}

// Observe through the API server so a stale cache entry cannot authorize a
// replacement. WaitForFirstConsumer claims may be observed before they bind.
func (r *RestoreReconciler) observeSnapshotClaim(ctx context.Context, rs *v1.Restore, gs *v1.GameServer) (*corev1.PersistentVolumeClaim, error) {
	source, err := snapshotTargetSource(gs)
	if err != nil {
		return nil, err
	}
	if source != rs.Status.SnapshotID {
		return nil, fmt.Errorf("%w: server %s requests %q, expected %q", errSnapshotClaimConflict, gs.Name, source, rs.Status.SnapshotID)
	}
	pinned := rs.Annotations[restoreClaimAnnotation]
	claim, err := readOwnedSnapshotClaim(ctx, r.apiReader(), gs, source, pinned)
	if err != nil || claim == nil {
		return nil, err
	}
	if pinned == "" {
		if rs.Annotations == nil {
			rs.Annotations = make(map[string]string)
		}
		rs.Annotations[restoreClaimAnnotation] = restoreIdentityJSON(claim.Name, claim.UID)
		if err := r.Update(ctx, rs); err != nil {
			return nil, fmt.Errorf("record target PVC identity: %w", err)
		}
	}
	return claim, nil
}
