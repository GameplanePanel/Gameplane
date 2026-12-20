package auth

import (
	"context"
	"database/sql"
	"fmt"
	"sort"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// LoadPerms resolves the user's effective permission set from their role
// bindings, three-level map: cluster → namespace → permission set.
// It joins each binding's role to its permission rows, so a permission
// edit takes effect on the user's next request without re-issuing their
// session.
func (s *SessionStore) LoadPerms(ctx context.Context, userID int64) (map[string]map[string]map[string]struct{}, error) {
	if s.workloads == nil || ctx.Value(streamCredentialKey{}) != nil {
		return LoadPrimaryPerms(ctx, s.db.DB, userID)
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if s.db.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := s.db.DB.BeginTx(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("begin permission snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	perms, err := LoadPrimaryPerms(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	grants, err := ReadWorkloadGrants(ctx, tx, userID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("finish permission snapshot: %w", err)
	}
	verified := VerifiedScopes(ctx, s.workloads, grants)
	AddWorkloadPerms(perms, grants, verified, s.workloadEligible)
	return perms, ctx.Err()
}

// LoadPrimaryPerms resolves the caller's current logical primary assignment.
// Pass the user-management transaction when authorizing an account mutation.
func LoadPrimaryPerms(ctx context.Context, q db.Reader, userID int64) (map[string]map[string]map[string]struct{}, error) {
	return loadPrimaryPerms(ctx, q, userID, false)
}

func loadPrimaryPerms(ctx context.Context, q db.Reader, userID int64, previewReactivation bool) (map[string]map[string]map[string]struct{}, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT b.cluster, b.namespace, rp.permission, r.name, r.builtin
		FROM user_role_bindings b
		JOIN users u ON u.id = b.user_id AND u.role = b.role_name
		JOIN roles r ON r.name = b.role_name
		JOIN role_permissions rp ON rp.role_name = b.role_name
		WHERE b.user_id = ? AND ((`+activeAccountSQL+`) OR ?) AND b.binding_kind = 'primary'
		  AND b.cluster = 'local' AND b.namespace = '*'`, userID, previewReactivation)
	if err != nil {
		return nil, fmt.Errorf("load permissions for user %d: %w", userID, err)
	}
	defer func() { _ = rows.Close() }()

	perms := map[string]map[string]map[string]struct{}{}
	for rows.Next() {
		var cluster, ns, perm, role string
		var builtin int
		if err := rows.Scan(&cluster, &ns, &perm, &role, &builtin); err != nil {
			return nil, fmt.Errorf("scan permission: %w", err)
		}
		if perm == "*" {
			if role != "admin" || builtin != 1 {
				continue
			}
			// The protected identity covers future registrations without a
			// per-cluster row. Only this query emits a virtual wildcard.
			perms["*"] = map[string]map[string]struct{}{"*": {"*": {}}}
		}
		if perms[cluster] == nil {
			perms[cluster] = map[string]map[string]struct{}{}
		}
		if perms[cluster][ns] == nil {
			perms[cluster][ns] = map[string]struct{}{}
		}
		perms[cluster][ns][perm] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate permissions: %w", err)
	}
	return perms, nil
}

// PermsToJSON flattens the in-memory three-level permission set into a
// JSON-friendly namespace→permissions map. It merges permissions across
// all clusters, so the frontend sees the union of what the user can do
// (permissions are cluster-agnostic for most features). It is the single
// source of truth for the `permissions` field on both /users/me and the
// /auth/login response. Returns nil for an empty set so callers can omitempty.
func PermsToJSON(perms map[string]map[string]map[string]struct{}) map[string][]string {
	if len(perms) == 0 {
		return nil
	}
	merged := make(map[string]map[string]struct{})
	for _, clusterPerms := range perms {
		for ns, permSet := range clusterPerms {
			if merged[ns] == nil {
				merged[ns] = make(map[string]struct{})
			}
			for p := range permSet {
				merged[ns][p] = struct{}{}
			}
		}
	}
	out := make(map[string][]string, len(merged))
	for ns, set := range merged {
		keys := make([]string, 0, len(set))
		for p := range set {
			keys = append(keys, p)
		}
		sort.Strings(keys)
		out[ns] = keys
	}
	return out
}

// PermsByClusterToJSON preserves the cluster dimension of the permission set,
// returning cluster→namespace→permissions. Unlike PermsToJSON (which merges
// across clusters for backward compatibility), this structure allows the
// frontend to exactly mirror the server's User.Can() logic and determine
// cluster-specific access without triggering 403 errors. It returns nil for
// an empty set so callers can omitempty.
func PermsByClusterToJSON(perms map[string]map[string]map[string]struct{}) map[string]map[string][]string {
	if len(perms) == 0 {
		return nil
	}
	out := make(map[string]map[string][]string, len(perms))
	for cluster, clusterPerms := range perms {
		out[cluster] = make(map[string][]string, len(clusterPerms))
		for ns, permSet := range clusterPerms {
			keys := make([]string, 0, len(permSet))
			for p := range permSet {
				keys = append(keys, p)
			}
			sort.Strings(keys)
			out[cluster][ns] = keys
		}
	}
	return out
}

// Can reports whether the user holds perm. namespaced indicates whether the
// permission is scoped to a namespace+cluster (servers, backups, …) or is
// cluster-scoped control-plane state (users, roles, config, …).
//
//   - Installation-wide permissions come from the logical primary binding.
//     Primary admin authority adds a virtual all-cluster grant. A scoped
//     wildcard alone cannot authorize protected panel operations.
//   - Namespaced perms are gated by the request's target cluster (or the "*"
//     wildcard cluster): a cluster-wide binding on that cluster, or a binding
//     in the exact (cluster, namespace), grants them. A binding on one cluster
//     never confers the permission on another — that prevents cross-cluster
//     privilege escalation.
//   - The "*" permission wildcard (the built-in admin role) matches any perm
//     but is still subject to the same cluster gating for namespaced perms.
//   - Inventory, modules and templates always require a cluster-wide grant on the
//     selected cluster or wildcard cluster, regardless of namespaced. An
//     omitted cluster selects the home cluster; namespace grants never qualify.
func (u *User) Can(perm string, namespaced bool, cluster, ns string) bool {
	if u == nil {
		return false
	}
	// cwHolds: does the user hold perm cluster-wide (namespace "*") on cluster ck?
	cwHolds := func(ck string) bool {
		return permSetHas(u.Perms[ck]["*"], "*") || permSetHas(u.Perms[ck]["*"], perm)
	}
	switch perm {
	case "cluster:read", "cluster:health:read", "cluster:nodes:read", "cluster:storage:read", "cluster:usage:read",
		"modules:read", "modules:manage", "templates:read", "templates:write", "templates:admin":
		if cluster == "" {
			cluster = scope.DefaultCluster
		}
		return cwHolds(cluster) || cwHolds("*")
	}
	if !namespaced {
		if perm == "*" {
			return u.IsPrimaryAdmin()
		}
		// A workload wildcard must not confer panel authority.
		return u.IsPrimaryAdmin() || permSetHas(u.Perms[scope.DefaultCluster]["*"], perm)
	}
	// Namespaced perm: gated by the target cluster or the "*" wildcard cluster.
	for _, ck := range []string{cluster, "*"} {
		if cwHolds(ck) {
			return true
		}
		if ns != "" && ns != "*" {
			if permSetHas(u.Perms[ck][ns], "*") || permSetHas(u.Perms[ck][ns], perm) {
				return true
			}
		}
	}
	return false
}

// CanDiscoverCluster permits selecting a cluster without granting node inventory
// access. Server and backup-destination readers still need to find their cluster.
func (u *User) CanDiscoverCluster(cluster string) bool {
	if u == nil {
		return false
	}
	// Existing control-plane administrators need assignment/registration
	// targets before a target-cluster grant exists. This is metadata only.
	if u.Can("users:manage", false, "", "") || u.Can("cluster:manage", false, "", "") {
		return true
	}
	if u.Can("security:rootOverrides:read", true, cluster, "") || u.InventoryOn(cluster).Allows("/fleet/inventory") || u.Can("modules:read", true, cluster, "") || u.Can("modules:manage", true, cluster, "") {
		return true
	}
	// Install-time storage is now displayed in the local cluster's configuration.
	// A central configuration grant must not reveal remote registrations.
	if cluster == scope.DefaultCluster && (u.Can("config:read", false, "", "") || u.Can("config:manage", false, "", "")) {
		return true
	}
	for _, ck := range []string{cluster, "*"} {
		for _, perms := range u.Perms[ck] {
			if permSetHas(perms, "*") || permSetHas(perms, "servers:read") || permSetHas(perms, "destinations:read") || permSetHas(perms, "destinations:manage") || permSetHas(perms, "bindings:read") || permSetHas(perms, "scopeRoles:read") {
				return true
			}
		}
	}
	return false
}

// IsPrimaryAdmin reports the virtual grant produced by the trusted primary
// role, protected wildcard and logical binding in the same SQL snapshot.
func (u *User) IsPrimaryAdmin() bool {
	return u != nil && permSetHas(u.Perms["*"]["*"], "*")
}

// permSetHas is nil-safe: indexing a nil map yields ok=false.
func permSetHas(set map[string]struct{}, key string) bool {
	_, ok := set[key]
	return ok
}
