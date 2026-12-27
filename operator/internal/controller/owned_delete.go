package controller

import (
	"context"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// deleteIfControlledBy only removes private resources of this GameServer.
// Shared objects and stale, foreign or non-controller references are left alone.
func (r *GameServerReconciler) deleteIfControlledBy(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, obj client.Object,
	opts ...client.DeleteOption,
) error {
	// Read from the cache to check ownership.
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}

	if !hasSoleController(obj, gs, "GameServer") {
		return nil
	}
	if sec, ok := obj.(*corev1.Secret); ok && !r.generatedSecretAllowed(gs, sec) {
		return nil
	}

	// Delete it, preconditioned on the UID we just verified ownership of.
	// Without this, an object deleted and replaced at the same name between
	// the ownership check above and this Delete reaching the API server
	// would still match on name and be deleted, even though this GameServer
	// never controlled the replacement.
	// Also fence ownership changes to the same object between the read and delete.
	uid, version := obj.GetUID(), obj.GetResourceVersion()
	opts = append(opts, client.Preconditions{UID: &uid, ResourceVersion: &version})
	return client.IgnoreNotFound(r.Delete(ctx, obj, opts...))
}
