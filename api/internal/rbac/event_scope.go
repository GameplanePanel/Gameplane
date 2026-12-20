package rbac

import (
	"context"
	"database/sql"
	"net/http"
	"sync/atomic"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type eventScopeKey struct{}

type eventScope struct {
	id       scope.WorkloadIdentity
	registry *kube.Registry
	client   *kube.Client
	server   atomic.Pointer[string]
}

// Bind the selected registration and namespace before the stream middleware
// starts its timer. Every frame still needs its own resource authorization.
func dispatchEvents(w http.ResponseWriter, req *http.Request, next http.Handler, reg *kube.Registry) {
	ctx := req.Context()
	caller := auth.UserFromContext(ctx)
	ns, err := scope.Resolve(req)
	if err != nil || reg == nil || caller == nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	cl, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	k, ok := reg.Get(cl)
	if !ok || k == nil || k.Dynamic == nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	id, err := reg.ResolveWorkloadScope(ctx, cl, ns)
	pin := &eventScope{id: id, registry: reg, client: k}
	if err != nil || !id.Verified() || !pin.permitted(ctx, caller.ID) {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	next.ServeHTTP(w, req.WithContext(context.WithValue(auth.WithStreamPolicy(ctx, ""), eventScopeKey{}, pin)))
}

func (e *eventScope) matches(id scope.WorkloadIdentity) bool {
	current, ok := e.registry.Get(e.id.Cluster)
	return ok && current == e.client && id == e.id
}

// A subscription must not reveal a registration or namespace by opening an
// empty stream. Collection readers can watch future arrivals. Everyone else
// needs a currently visible UID. The handler checks each frame independently.
func (e *eventScope) permitted(ctx context.Context, actor int64) bool {
	rt, caller := access.RuntimeFrom(ctx), auth.UserFromContext(ctx)
	_, token := auth.MCPTokenFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	if actor <= 0 || caller == nil || caller.ID != actor || token || sftp || rt == nil || rt.Registry != e.registry || rt.Store == nil || !e.matches(e.id) {
		return false
	}
	broad, active := e.collections(ctx, rt, caller)
	if !active {
		return false
	}
	if !broad {
		var prior string
		if previous := e.server.Load(); previous != nil {
			prior = *previous
		}
		name := rt.EventServer(ctx, actor, e.id, prior)
		if name == "" {
			return false
		}
		if name != prior {
			e.server.Store(&name)
		}
	}
	live, err := e.registry.ResolveWorkloadScope(ctx, e.id.Cluster, e.id.Namespace)
	return err == nil && e.matches(live)
}

func (e *eventScope) collections(ctx context.Context, rt *access.Runtime, caller *auth.User) (broad, active bool) {
	opts := &sql.TxOptions{ReadOnly: true}
	if rt.Store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := rt.Store.DB.BeginTx(ctx, opts)
	if err != nil {
		return false, false
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		return false, false
	}
	perms, err := auth.LoadPrimaryPerms(ctx, tx, caller.ID)
	if err != nil {
		return false, false
	}
	grants, err := auth.ReadWorkloadGrants(ctx, tx, caller.ID)
	if err != nil {
		return false, false
	}
	whole := scope.WorkloadIdentity{Cluster: e.id.Cluster, Namespace: "*", RegistrationUID: e.id.RegistrationUID}
	auth.AddWorkloadPerms(perms, grants, map[scope.WorkloadIdentity]bool{whole: true, e.id: true}, WorkloadPermissionAllowed)
	current := &auth.User{ID: caller.ID, Perms: perms}
	can := func(key string) bool {
		return caller.Can(key, true, e.id.Cluster, e.id.Namespace) && current.Can(key, true, e.id.Cluster, e.id.Namespace)
	}
	return can("servers:read") || can("templates:read") ||
		can("servers:inventory") && (can("backups:read") || can("schedules:read")), true
}

// EventScopeMatches compares a fresh watch identity to the original admission.
// A handler outside the event middleware has no additional binding.
func EventScopeMatches(ctx context.Context, id scope.WorkloadIdentity) bool {
	pin, ok := ctx.Value(eventScopeKey{}).(*eventScope)
	return !ok || pin.matches(id)
}
