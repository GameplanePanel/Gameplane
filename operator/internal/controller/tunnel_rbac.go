package controller

import (
	"context"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// tunnelServiceAccountName is the per-GameServer ServiceAccount the tunnel
// pod runs as, isolated from the game pod's agent ServiceAccount.
func tunnelServiceAccountName(gs *gameplanev1alpha1.GameServer) string {
	return gs.Name + "-tunnel"
}

// reconcileTunnelRBAC gives the tunnel pod an identity to patch the
// GameServer's status subresource with the playit-assigned endpoint.
// The grant is as narrow as RBAC allows: one ServiceAccount per GameServer,
// bound to a Role whose only rule is patch on this GameServer's status
// subresource via resourceNames. All three objects are owned by the
// GameServer so they're GC'd with it.
//
// When needPlayitRBAC is false, reconcileTunnelRBAC converges the RBAC
// objects to absent (deletes them if they exist and are owned by this
// GameServer). Only playit needs the grant, so this keeps the API surface
// tidy when playit is not in use.
func (r *GameServerReconciler) reconcileTunnelRBAC(
	ctx context.Context, gs *gameplanev1alpha1.GameServer, needPlayitRBAC bool,
) error {
	name := tunnelServiceAccountName(gs)
	return r.reconcileServerRBAC(ctx, gs, serverRBAC{
		account: name, role: name + "-tunnel", binding: name + "-tunnel",
		resource: "gameservers/status", verbs: []string{"patch"},
	}, needPlayitRBAC)
}
