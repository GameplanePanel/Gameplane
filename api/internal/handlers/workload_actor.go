package handlers

import (
	"context"
	"database/sql"
	"fmt"
	"maps"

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
	rootPolicy bool
}

func beginWorkloadRead(ctx context.Context, store *db.Store) (*sql.Tx, error) {
	opts := &sql.TxOptions{ReadOnly: true}
	if store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	return store.DB.BeginTx(ctx, opts)
}

func workloadIdentities(id scope.WorkloadIdentity) map[scope.WorkloadIdentity]bool {
	whole := scope.WorkloadIdentity{Cluster: id.Cluster, Namespace: "*", RegistrationUID: id.RegistrationUID}
	return map[scope.WorkloadIdentity]bool{whole: true, id: true}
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
	tx, err := beginWorkloadRead(ctx, rt.Store)
	if err != nil {
		return nil, fmt.Errorf("begin workload authorization: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, caller.ID, workloadIdentities(target))
	if err != nil {
		return nil, fmt.Errorf("read workload authorization: %w", err)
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
	return actor.projectWorkload(ctx, target, check.rootPolicy), nil
}

// A shared SQL snapshot may cover many workloads. Only the grants verified
// for this exact registration and namespace can enter its permission map.
func (actor scopeActor) projectWorkload(ctx context.Context, target scope.WorkloadIdentity, rootPolicy bool) *auth.User {
	caller := auth.UserFromContext(ctx)
	if caller == nil || actor.user == nil || caller.ID != actor.user.ID || !actor.verified[target] {
		return nil
	}
	_, mcp := auth.MCPTokenFromContext(ctx)
	if !mcp && caller.IsPrimaryAdmin() && actor.user.IsPrimaryAdmin() {
		return caller
	}
	cl, ns := target.Cluster, target.Namespace
	live := *actor.user
	live.Perms = maps.Clone(actor.user.Perms)
	if primary := live.Perms[cl]; primary != nil {
		live.Perms[cl] = maps.Clone(primary)
		for name, keys := range primary {
			live.Perms[cl][name] = maps.Clone(keys)
		}
	}
	auth.AddWorkloadPerms(live.Perms, actor.grants, workloadIdentities(target), rbac.WorkloadPermissionAllowed)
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
	if rootPolicy && !mcp && cl == scope.DefaultCluster && ns == "*" {
		user.Perms[cl]["*"] = map[string]struct{}{}
		for _, key := range []string{"config:read", "config:manage"} {
			if caller.Can(key, false, "", "") && live.Can(key, false, "", "") {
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
			if !holds(caller, key, ns) || !holds(&live, key, ns) {
				continue
			}
			targetNS := ns
			if holds(caller, key, "*") && holds(&live, key, "*") {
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
	return &user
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
