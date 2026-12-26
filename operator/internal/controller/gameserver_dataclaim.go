package controller

import (
	"context"
	"errors"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	// dataClaimReattachAnnotation on a PVC named <server>-data is the explicit,
	// deliberate way to hand retained data to a GameServer. Its value must equal
	// the GameServer's name. Without it the operator never adopts a claim it does
	// not already control.
	dataClaimReattachAnnotation = "gameplane.local/reattach-to"

	// GameServerConditionReasonDataClaimNotOwned is the Ready=False reason while
	// an existing <server>-data claim is not controlled by the GameServer.
	GameServerConditionReasonDataClaimNotOwned = "DataClaimNotOwned"

	// dataClaimBlockedRetry is how often a blocked GameServer re-checks the
	// claim. Unowned claims are not watched, so an added re-attach annotation
	// is seen on the next pass.
	dataClaimBlockedRetry = 15 * time.Second
)

// errDataClaimNotOwned reports that <gs>-data exists, is not controlled by the
// GameServer, and carries no valid re-attach annotation for it.
var errDataClaimNotOwned = errors.New("data claim exists and is not controlled by this GameServer")

// dataClaimAdoption decides what reconcilePVC may do with pvc, as read from the
// cluster. adopt is true only for an unowned claim whose re-attach annotation
// names this GameServer. A claim that does not exist yet, or that this
// GameServer already controls, returns (false, nil).
func dataClaimAdoption(gs *gameplanev1alpha1.GameServer, pvc *corev1.PersistentVolumeClaim) (adopt bool, err error) {
	key := client.ObjectKeyFromObject(pvc)
	if gs.UID == "" || gs.DeletionTimestamp != nil || gs.Name == "" || gs.Namespace == "" ||
		pvc.Name != gs.Name+"-data" || pvc.Namespace != gs.Namespace || pvc.DeletionTimestamp != nil {
		return false, fmt.Errorf("%w: %s has no live matching server or is being deleted", errDataClaimNotOwned, key)
	}
	if pvc.ResourceVersion == "" {
		if pvc.UID != "" || len(pvc.OwnerReferences) != 0 {
			return false, fmt.Errorf("%w: %s has no resource version", errDataClaimNotOwned, key)
		}
		return false, nil
	}
	if hasSoleController(pvc, gs, "GameServer") {
		return false, nil
	}
	if len(pvc.OwnerReferences) != 0 {
		return false, fmt.Errorf("%w: %s already has an owner", errDataClaimNotOwned, key)
	}
	want, ok := pvc.Annotations[dataClaimReattachAnnotation]
	switch {
	case !ok:
		return false, fmt.Errorf("%w: %s exists without an owner; to re-attach its data to GameServer %s, annotate it %s=%s",
			errDataClaimNotOwned, key, gs.Name, dataClaimReattachAnnotation, gs.Name)
	case want != gs.Name:
		return false, fmt.Errorf("%w: %s is marked for re-attachment to GameServer %q, not %q",
			errDataClaimNotOwned, key, want, gs.Name)
	}
	return true, nil
}

// recordDataClaimEvent emits an event on gs. It is a no-op without an
// EventRecorder.
func (r *GameServerReconciler) recordDataClaimEvent(gs *gameplanev1alpha1.GameServer, eventType, reason, message string) {
	if r.EventRecorder == nil {
		return
	}
	r.EventRecorder.Eventf(gs, nil, eventType, reason, reason, "%s", message)
}

// setDataClaimBlocked reports a refused data claim on the GameServer (phase
// Pending, Ready=False/DataClaimNotOwned) and emits a Warning event. The claim
// itself is never modified.
func (r *GameServerReconciler) setDataClaimBlocked(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, cause error,
) error {
	msg := cause.Error()
	r.recordDataClaimEvent(gs, corev1.EventTypeWarning, GameServerConditionReasonDataClaimNotOwned, msg)
	// Patch (not Update) so a concurrent status.agent write is not reverted.
	base := gs.DeepCopy()
	gs.Status.Phase = gameplanev1alpha1.GameServerPhasePending
	gs.Status.Conditions = upsertCondition(gs.Status.Conditions, metav1.Condition{
		Type:   "Ready",
		Status: metav1.ConditionFalse,
		// A string literal, not the constant: operator/hack/condition-ids
		// collects Reason literals to guard the condition.* language-pack ids.
		Reason:             "DataClaimNotOwned",
		Message:            msg,
		ObservedGeneration: gs.Generation,
	})
	// The dashboard renders condition.ready.dataclaimnotowned as "{detail}".
	setConditionArgs(&gs.Status, "Ready", map[string]string{"detail": msg})
	if err := r.Status().Patch(ctx, gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("report blocked data claim: %w", err)
	}
	return nil
}
