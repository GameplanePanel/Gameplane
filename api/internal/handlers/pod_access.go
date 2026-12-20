package handlers

import (
	"context"
	"database/sql"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// podCollection pins the client and namespace around a Kubernetes read.
// The caller invokes current after projecting rows and before sending them.
// Evaluate server Blocks separately for each workload in a game namespace.
func (h *podsHandler) podCollection(w http.ResponseWriter, req *http.Request) (k *kube.Client, ns string, current func() bool) {
	ns, ok := h.podsNamespace(w, req)
	if !ok {
		return nil, "", nil
	}
	k, ok = resolveAccessCluster(w, req, h.reg)
	if !ok {
		return nil, "", nil
	}
	ctx := req.Context()
	rt := access.RuntimeFrom(ctx)
	cluster := scope.RequestedCluster(req)
	pin := h.reg.PinWorkloadClient(cluster)
	if pin.Client() != k || !pin.Current(h.reg, cluster) {
		accountDenied(w, req)
		return nil, "", nil
	}
	w.Header().Set("Cache-Control", "no-store")
	if h.isControlPlane(req) && !scope.Allowed(ns) {
		return k, ns, func() bool {
			return currentControlPlaneReader(ctx, rt.Store) && pin.Current(h.reg, cluster)
		}
	}
	initial, err := h.reg.ResolveWorkloadScope(ctx, cluster, ns)
	if err != nil || !initial.Verified() || !pin.Current(h.reg, cluster) {
		accountDenied(w, req)
		return nil, "", nil
	}
	return k, ns, func() bool {
		actor, err := currentWorkloadRead(ctx, rt, k, cluster, ns, workloadReadCheck{
			verify: func(live scope.WorkloadIdentity, _ db.Reader) error {
				if live != initial {
					return errScopeChanged
				}
				return nil
			},
		})
		return err == nil && actor != nil && actor.Can("servers:read", true, cluster, ns) && pin.Current(h.reg, cluster)
	}
}

// A control-plane namespace outside the workload allowlist has no server
// targets. Verify the explicit administrator exception, including for MCP.
func currentControlPlaneReader(ctx context.Context, store *db.Store) bool {
	u := auth.UserFromContext(ctx)
	if store == nil || store.DB == nil || u == nil || !u.IsPrimaryAdmin() {
		return false
	}
	tx, err := store.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelSerializable})
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback() }()
	role, err := auth.WorkloadCredentialRole(ctx, tx)
	if err != nil {
		return false
	}
	perms, err := auth.LoadPrimaryPerms(ctx, tx, u.ID)
	live := auth.User{ID: u.ID, Role: role, Perms: perms}
	return err == nil && live.IsPrimaryAdmin() && ctx.Err() == nil
}

func podPolicyUnchanged(ctx context.Context, rt *access.Runtime, b access.Binding) bool {
	if !accessRuntimeReady(rt) {
		return false
	}
	s, err := access.ReloadForCaller(ctx, rt.Store, b.Snapshot.UserID, b.Server.Target)
	return err == nil && b.Snapshot.SameAuthority(s)
}

// Server routes need the original admission, including the callback for
// rechecking its action. A label or an unverified name is insufficient.
func podWorkload(w http.ResponseWriter, r *http.Request, reg *kube.Registry, name string) (*kube.Client, access.Binding, bool) {
	k, ok := resolveAccessCluster(w, r, reg)
	if !ok {
		return nil, access.Binding{}, false
	}
	ns, ok := resolveNS(w, r)
	if !ok {
		return nil, access.Binding{}, false
	}
	b, ok := boundWorkload(r, reg, k, ns, name)
	if !ok || b.Revalidate == nil {
		accountDenied(w, r)
		return nil, access.Binding{}, false
	}
	return k, b, true
}

// Named server reads also depend on the original route. Recheck the
// credential, placement and action, including the baseline view used for
// unredacted events or setup-container logs.
func currentPodResponse(w http.ResponseWriter, req *http.Request, k *kube.Client, b access.Binding) bool {
	live, ok := refreshedServerBinding(req.Context(), k, b)
	if !ok || !b.Snapshot.SameAuthority(live.Snapshot) {
		accountDenied(w, req)
		return false
	}
	return true
}
