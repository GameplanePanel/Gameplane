package handlers

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// currentWorkloadActor rechecks a concrete infrastructure request against the
// live registration, namespace and SQL principal. Keep the request credential
// as a ceiling, even if the principal received a broader role in the meantime.
func currentWorkloadActor(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) (*auth.User, error) {
	return currentWorkloadRead(ctx, rt, k, cl, ns, workloadReadCheck{})
}

type workloadReadCheck struct {
	verify     func(scope.WorkloadIdentity, db.Reader) error
	placement  bool
	rootPolicy bool
}

// Check other authorization rows in the same read-only snapshot.
// Keep all workload and registry requests outside this transaction.
func currentWorkloadRead(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string, check workloadReadCheck) (*auth.User, error) {
	caller := auth.UserFromContext(ctx)
	if caller == nil || caller.ID <= 0 {
		return nil, errScopeDenied
	}
	if rt == nil || rt.Store == nil || rt.Registry == nil || k == nil {
		return nil, errScopeChanged
	}
	current, ok := rt.Registry.Get(cl)
	if !ok || current != k {
		return nil, errScopeChanged
	}
	target, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || !target.Verified() {
		return nil, errScopeChanged
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if rt.Store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := rt.Store.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("begin workload authorization: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	whole := scope.WorkloadIdentity{Cluster: cl, Namespace: "*", RegistrationUID: target.RegistrationUID}
	verified := map[scope.WorkloadIdentity]bool{whole: true, target: true}
	actor, err := currentScopeActor(ctx, tx, caller.ID, verified)
	if err != nil {
		return nil, fmt.Errorf("read workload authorization: %w", err)
	}
	// A read-only placement query may list the templates the actor could
	// deploy. Never put that write authority on the token's returned user.
	if check.placement {
		eligible := func(key string) bool { return caller.Can(key, true, cl, ns) && actor.can(target, key) }
		if !eligible("servers:create") && !eligible("servers:write") {
			return nil, errScopeDenied
		}
	}
	if check.verify != nil {
		if err := check.verify(target, tx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish workload authorization: %w", err)
	}
	// The standalone registration resolver can need the same SQLite
	// connection. Finish the database snapshot before consulting it again.
	live, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	current, ok = rt.Registry.Get(cl)
	if err != nil || live != target || !ok || current != k {
		return nil, errScopeChanged
	}
	_, mcp := auth.MCPTokenFromContext(ctx)
	if !mcp && caller.IsPrimaryAdmin() && actor.user.IsPrimaryAdmin() {
		return caller, nil
	}
	auth.AddWorkloadPerms(actor.user.Perms, actor.grants, verified, rbac.WorkloadPermissionAllowed)
	user := *caller
	user.Role = actor.user.Role
	if user.Role == "admin" {
		user.Role = ""
	}
	// Either side can have a cluster-wide grant while the other side has a
	// single namespace. Keep exactly their overlap on the requested workload.
	user.Perms = map[string]map[string]map[string]struct{}{cl: {}}
	// Only the local root switch also accepts the original panel config
	// permissions. Never export those keys to a remote workload or token.
	if check.rootPolicy && !mcp && cl == scope.DefaultCluster && ns == "*" {
		user.Perms[cl]["*"] = map[string]struct{}{}
		for _, key := range []string{"config:read", "config:manage"} {
			if caller.Can(key, false, "", "") && actor.user.Can(key, false, "", "") {
				user.Perms[cl]["*"][key] = struct{}{}
			}
		}
	}
	// MCP may list redacted metadata through the historical capture grant.
	// Project only the matching backend view, never the management key.
	holds := func(u *auth.User, key, namespace string) bool {
		if mcp && (key == "captures:server:read" || key == "captures:node:read") {
			return rbac.InfrastructureAllowed(u, cl, namespace, key, "captures:manage")
		}
		return u.Can(key, true, cl, namespace)
	}
	for _, group := range rbac.Catalog {
		for _, permission := range group.Permissions {
			key := permission.Key
			if !rbac.WorkloadPermissionAllowed(key, false) || mcp && !mcpWorkloadView(key) {
				continue
			}
			if !holds(caller, key, ns) || !holds(actor.user, key, ns) {
				continue
			}
			targetNS := ns
			if holds(caller, key, "*") && holds(actor.user, key, "*") {
				targetNS = "*"
			} else if !rbac.WorkloadPermissionAllowed(key, true) {
				continue
			}
			if user.Perms[cl][targetNS] == nil {
				user.Perms[cl][targetNS] = map[string]struct{}{}
			}
			user.Perms[cl][targetNS][key] = struct{}{}
		}
	}
	return &user, nil
}

// MCPTokenGuard checks the exact method and path. Retain only concrete
// workload views used by its discovery and resource projections. An admin
// wildcard, a management key or a download duty must never cross this boundary.
func mcpWorkloadView(key string) bool {
	switch key {
	case "servers:read", "servers:inventory", "templates:read", "templates:use",
		"destinations:read", "destinations:use", "backups:read", "schedules:read",
		"cluster:read", "cluster:health:read", "cluster:nodes:read", "cluster:storage:read", "cluster:usage:read",
		"modules:read", "modules:installed:read", "moduleSources:read", "captures:server:read", "captures:node:read":
		return true
	}
	return false
}
