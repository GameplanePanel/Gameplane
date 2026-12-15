package auth

import (
	"context"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// WorkloadGrants combines the UIDs persisted in a binding with the actions in
// the current role revision. User-level permissions never come from a legacy row.
type WorkloadGrants struct {
	Scope       scope.WorkloadIdentity
	Role        string
	Permissions []string
	Selections  map[string][]string
}

// ReadWorkloadGrants loads candidates whose identities must still be verified.
func ReadWorkloadGrants(ctx context.Context, q db.Reader, userID int64) ([]WorkloadGrants, error) {
	return readWorkloadGrants(ctx, q, userID, false)
}

// PreviewReactivationGrants models dormant assignments for administrator
// impact reports only. These grants must never be used to authorize requests.
func PreviewReactivationGrants(ctx context.Context, q db.Reader, userID int64) (map[string]map[string]map[string]struct{}, []WorkloadGrants, error) {
	perms, err := loadPrimaryPerms(ctx, q, userID, true)
	if err != nil {
		return nil, nil, fmt.Errorf("preview primary permissions: %w", err)
	}
	work, err := readWorkloadGrants(ctx, q, userID, true)
	if err != nil {
		return nil, nil, fmt.Errorf("preview workload grants: %w", err)
	}
	return perms, work, nil
}

func readWorkloadGrants(ctx context.Context, q db.Reader, userID int64, previewReactivation bool) ([]WorkloadGrants, error) {
	rows, err := q.QueryContext(ctx, `
		SELECT b.role_name, b.cluster, b.namespace, b.registration_uid, b.namespace_uid,
		       COALESCE(p.permission, ''),COALESCE(t.target_uid,'')
		FROM user_role_bindings b JOIN users u ON u.id = b.user_id
		JOIN roles r ON r.name = b.role_name
		LEFT JOIN role_permissions p ON p.role_name = r.name
		LEFT JOIN workload_permission_targets t ON t.role_name=p.role_name AND t.permission=p.permission
		LEFT JOIN workload_role_scopes s ON s.role_name = r.name
		WHERE b.user_id = ? AND ((`+credentialAccount+`) OR ?) AND b.binding_kind = 'workload'
		  AND (s.role_name IS NULL OR (s.cluster = b.cluster AND s.registration_uid = b.registration_uid
		       AND (s.namespace = '*' OR (s.namespace = b.namespace AND s.namespace_uid = b.namespace_uid))))
		ORDER BY b.cluster, b.namespace, b.registration_uid, b.namespace_uid, b.role_name,p.permission,t.target_uid`, userID, previewReactivation)
	if err != nil {
		return nil, fmt.Errorf("read workload grants: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var grants []WorkloadGrants
	for rows.Next() {
		var grant WorkloadGrants
		var key, target string
		s := &grant.Scope
		if err := rows.Scan(&grant.Role, &s.Cluster, &s.Namespace, &s.RegistrationUID, &s.NamespaceUID, &key, &target); err != nil {
			return nil, fmt.Errorf("scan workload grant: %w", err)
		}
		if len(grants) == 0 || grants[len(grants)-1].Scope != *s || grants[len(grants)-1].Role != grant.Role {
			grants = append(grants, grant)
		}
		if key != "" {
			i := len(grants) - 1
			g := &grants[i]
			if len(g.Permissions) == 0 || g.Permissions[len(g.Permissions)-1] != key {
				g.Permissions = append(g.Permissions, key)
			}
			if target != "" {
				if g.Selections == nil {
					g.Selections = map[string][]string{}
				}
				g.Selections[key] = append(g.Selections[key], target)
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate workload grants: %w", err)
	}
	return grants, nil
}

// VerifiedScopes resolves each distinct target once per policy decision. Run
// before beginning a SQL transaction: standalone registration reads also use
// panel SQL. An unavailable registration contributes no permissions.
func VerifiedScopes(ctx context.Context, resolver scope.WorkloadResolver, grants []WorkloadGrants) map[scope.WorkloadIdentity]bool {
	verified := map[scope.WorkloadIdentity]bool{}
	for _, grant := range grants {
		id := grant.Scope
		if _, seen := verified[id]; seen || resolver == nil || !id.Verified() {
			continue
		}
		live, err := resolver.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
		verified[id] = err == nil && live == id
	}
	return verified
}

// WorkloadEligibility checks the catalog scope for one fleet key.
type WorkloadEligibility func(key string, exactNamespace bool) bool

// AddWorkloadPerms merges eligible workload grants with their verified scopes.
func AddWorkloadPerms(perms map[string]map[string]map[string]struct{}, grants []WorkloadGrants, verified map[scope.WorkloadIdentity]bool, eligible WorkloadEligibility) {
	if eligible == nil {
		return
	}
	for _, grant := range grants {
		id := grant.Scope
		if !verified[id] {
			continue
		}
		for _, key := range grant.Permissions {
			if key == "*" || !eligible(key, id.Namespace != "*") {
				continue
			}
			if perms[id.Cluster] == nil {
				perms[id.Cluster] = map[string]map[string]struct{}{}
			}
			if perms[id.Cluster][id.Namespace] == nil {
				perms[id.Cluster][id.Namespace] = map[string]struct{}{}
			}
			perms[id.Cluster][id.Namespace][key] = struct{}{}
		}
	}
}

// SetWorkloadPolicy installs the live registration resolver and fleet catalog
// scope checks on the session store before it begins serving requests.
func (s *SessionStore) SetWorkloadPolicy(resolver scope.WorkloadResolver, eligible WorkloadEligibility) {
	s.workloads = resolver
	s.workloadEligible = eligible
}
