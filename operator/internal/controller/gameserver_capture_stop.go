package controller

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const captureStopOwnerIndex = "gameplane.local/capture-stop-owner-uid"

// Index both controller and non-controller owners. The API creates captures
// with a single owner and the operator also adopts direct submissions.
func captureStopOwner(obj client.Object) []string {
	nc, ok := obj.(*gp.NetworkCapture)
	if !ok || nc == nil || len(nc.OwnerReferences) != 1 || isTerminalCapturePhase(nc.Status.Phase) {
		return nil
	}
	if _, requested := nc.Annotations[stopRequestedAnnotation]; requested {
		return nil
	}
	ref := nc.OwnerReferences[0]
	if ref.UID == "" || ref.Kind != "GameServer" || ref.APIVersion != gp.GroupVersion.String() || ref.Name != nc.Spec.ServerRef.Name {
		return nil
	}
	return []string{string(ref.UID)}
}

func (r *GameServerReconciler) captureStopCandidates(ctx context.Context, gs *gp.GameServer) ([]gp.NetworkCapture, error) {
	var captures gp.NetworkCaptureList
	status := gs.Status.Capture
	// reconcileStatus acknowledges a new generation after reconcileCapture.
	// A disable or a previously ready/active capture cannot wait for cache sync.
	if r.captureIndex == nil || gs.Status.ObservedGeneration != gs.Generation || status == nil || status.Ready || status.ActiveCapture != nil {
		if err := r.wipeReader().List(ctx, &captures, client.InNamespace(gs.Namespace)); err != nil {
			return nil, err
		}
		return captures.Items, nil
	}

	// Heartbeats on settled disabled servers usually have no candidates.
	// Only the live capture with the original UID can authorize a stop.
	if err := r.captureIndex.List(ctx, &captures, client.InNamespace(gs.Namespace),
		client.MatchingFields{captureStopOwnerIndex: string(gs.UID)}); err != nil {
		return nil, err
	}
	var result []gp.NetworkCapture
	for i := range captures.Items {
		candidate := &captures.Items[i]
		var live gp.NetworkCapture
		err := r.wipeReader().Get(ctx, client.ObjectKeyFromObject(candidate), &live)
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read live capture %s: %w", candidate.Name, err)
		}
		if live.UID != "" && live.UID == candidate.UID {
			result = append(result, live)
		}
	}
	return result, nil
}
