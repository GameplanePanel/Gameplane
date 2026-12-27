package controller

import (
	"context"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// agentServiceAccountName is the per-GameServer ServiceAccount the game
// pod runs as (unless spec.serviceAccountName overrides it).
func agentServiceAccountName(gs *gameplanev1alpha1.GameServer) string {
	return gs.Name + "-agent"
}

// reconcileAgentRBAC gives the game pod an identity the agent sidecar
// can use for its status heartbeat (agent/internal/heartbeat patches
// gameservers/status with the pod's ServiceAccount). The grant is as
// narrow as RBAC allows: one ServiceAccount per GameServer, bound to a
// Role whose only rule is get/patch on this GameServer's status
// subresource via resourceNames. All three objects are owned by the
// GameServer so they're GC'd with it.
func (r *GameServerReconciler) reconcileAgentRBAC(
	ctx context.Context, gs *gameplanev1alpha1.GameServer,
) error {
	name := agentServiceAccountName(gs)
	return r.reconcileServerRBAC(ctx, gs, serverRBAC{
		account: name, role: name + "-heartbeat", binding: name + "-heartbeat",
		resource: "gameservers/status", verbs: []string{"get", "patch"},
	}, true)
}
