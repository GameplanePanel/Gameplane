package handlers

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// currentWorkloadActor rechecks a concrete infrastructure request against the
// live registration, namespace and SQL principal. Keep the request credential
// as a ceiling, even if the principal received a broader role in the meantime.
func currentWorkloadActor(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) (*auth.User, error) {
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
	if actor.user.IsPrimaryAdmin() {
		return caller, nil
	}
	auth.AddWorkloadPerms(actor.user.Perms, actor.grants, verified, rbac.WorkloadPermissionAllowed)
	user := *caller
	user.Perms = actor.user.Perms
	for cluster, namespaces := range user.Perms {
		for namespace, permissions := range namespaces {
			for key := range permissions {
				if !caller.Can(key, true, cluster, namespace) {
					delete(permissions, key)
				}
			}
		}
	}
	return &user, nil
}
