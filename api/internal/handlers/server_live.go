package handlers

import (
	"context"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
)

// Recheck the original credential, route and exact placement after a slow
// request. Body-dependent permissions must be verified against both snapshots.
func refreshedServerBinding(ctx context.Context, k *kube.Client, prior access.Binding) (access.Binding, bool) {
	rt := access.RuntimeFrom(ctx)
	if rt == nil || rt.Registry == nil || rt.Store == nil || !ws.StreamAuthorized(ctx) {
		return access.Binding{}, false
	}
	t := prior.Server.Target
	live, err := rt.RecoveryBinding(ctx, prior.Snapshot.UserID, t.Cluster, t.Namespace, t.Name, t.UID)
	client, found := rt.Registry.Get(t.Cluster)
	return live, err == nil && found && client == k && k != nil && t.UID != "" && t.RegistrationUID == live.Server.Target.RegistrationUID &&
		t.NamespaceUID == live.Server.Target.NamespaceUID && ctx.Err() == nil
}
