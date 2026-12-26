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
	id      scope.WorkloadIdentity
	runtime *access.Runtime
	caller  int64
	client  kube.WorkloadClientPin
	server  atomic.Pointer[string]
}

// Bind the selected registration and namespace before the stream middleware
// starts its timer. Every frame still needs its own resource authorization.
func dispatchEvents(w http.ResponseWriter, req *http.Request, next http.Handler, reg *kube.Registry) {
	ctx := req.Context()
	caller, rt := auth.UserFromContext(ctx), access.RuntimeFrom(ctx)
	_, token := auth.MCPTokenFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	ns, err := scope.Resolve(req)
	if err != nil || reg == nil || caller == nil || caller.ID <= 0 || token || sftp || rt == nil ||
		rt.Registry != reg || rt.Store == nil || rt.Store.DB == nil || ctx.Err() != nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	cl, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	client := reg.PinWorkloadClient(cl)
	k := client.Client()
	if k == nil || k.Dynamic == nil || k.Typed == nil || !client.Current(reg, cl) {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	id, err := reg.ResolveWorkloadScope(ctx, cl, ns)
	pin := &eventScope{id: id, runtime: rt, caller: caller.ID, client: client}
	if err != nil || !id.Verified() || id.Cluster != cl || id.Namespace != ns || !pin.permitted(ctx, caller.ID) {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	next.ServeHTTP(w, req.WithContext(context.WithValue(auth.WithStreamPolicy(ctx, ""), eventScopeKey{}, pin)))
}

func (e *eventScope) matches(ctx context.Context, id scope.WorkloadIdentity) bool {
	rt, caller := access.RuntimeFrom(ctx), auth.UserFromContext(ctx)
	if e == nil || ctx.Err() != nil || rt == nil || rt != e.runtime || rt.Store == nil || rt.Store.DB == nil ||
		caller == nil || caller.ID != e.caller || id != e.id || !e.client.Current(rt.Registry, id.Cluster) {
		return false
	}
	_, token := auth.MCPTokenFromContext(ctx)
	_, sftp := auth.SFTPCallerFromContext(ctx)
	return !token && !sftp
}

// A subscription must not reveal a registration or namespace by opening an
// empty stream. Collection readers can watch future arrivals. Everyone else
// needs a currently visible UID. The handler checks each frame independently.
func (e *eventScope) permitted(ctx context.Context, actor int64) bool {
	if e == nil || actor != e.caller || !e.matches(ctx, e.id) {
		return false
	}
	rt := e.runtime
	broad, active := e.collections(ctx, rt, auth.UserFromContext(ctx))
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
	if auth.StreamTick(ctx) {
		return e.client.CurrentStreamScope(ctx, e.id) && e.matches(ctx, e.id)
	}
	live, err := rt.Registry.ResolveWorkloadScope(ctx, e.id.Cluster, e.id.Namespace)
	return err == nil && e.matches(ctx, live)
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
// A legacy mount without event admission cannot prove the caller's scope.
func EventScopeMatches(ctx context.Context, id scope.WorkloadIdentity, client *kube.Client) bool {
	pin, ok := ctx.Value(eventScopeKey{}).(*eventScope)
	return ok && pin.matches(ctx, id) && pin.client.Client() == client
}
