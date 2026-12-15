package auth

import (
	"context"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// SelectedFleetTargets returns only choices contributed by a live assignment
// covering the verified workload identity. Call under the caller's snapshot.
func SelectedFleetTargets(ctx context.Context, q db.Reader, userID int64, target scope.WorkloadIdentity, key string) (map[string]bool, error) {
	return selectedTargets(ctx, q, userID, target, key, true)
}

// SelectedPrimaryTargets excludes supplemental assignments. A choice held
// on one workload cannot be delegated as part of a panel role.
func SelectedPrimaryTargets(ctx context.Context, q db.Reader, userID int64, target scope.WorkloadIdentity, key string) (map[string]bool, error) {
	return selectedTargets(ctx, q, userID, target, key, false)
}

func selectedTargets(ctx context.Context, q db.Reader, userID int64, target scope.WorkloadIdentity, key string, includeWorkloads bool) (map[string]bool, error) {
	out := map[string]bool{}
	if !target.Verified() {
		return out, nil
	}
	add := func(values []string) {
		if key == "servers:security" && len(values) == 0 {
			values = []string{"runAsUser", "runAsGroup", "fsGroup", "volumeOwnershipCheck"}
		}
		for _, v := range values {
			out[v] = true
		}
	}
	if target.Cluster == scope.DefaultCluster {
		rows, err := q.QueryContext(ctx, `SELECT COALESCE(t.target_uid,'') FROM users u JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role
   JOIN role_permissions p ON p.role_name=u.role LEFT JOIN workload_permission_targets t ON t.role_name=p.role_name AND t.permission=p.permission
   WHERE u.id=? AND `+activeAccountSQL+` AND p.permission=? AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*'`, userID, key)
		if err != nil {
			return nil, fmt.Errorf("read primary fleet target selections: %w", err)
		}
		var selected []string
		found := false
		for rows.Next() {
			var uid string
			if err := rows.Scan(&uid); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("scan primary fleet target selection: %w", err)
			}
			found = true
			if uid != "" {
				selected = append(selected, uid)
			}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("iterate primary fleet target selections: %w", err)
		}
		if found {
			add(selected)
		}
	}
	if !includeWorkloads {
		return out, nil
	}
	grants, err := ReadWorkloadGrants(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	for _, g := range grants {
		if g.Scope.Covers(target) && slices.Contains(g.Permissions, key) {
			add(g.Selections[key])
		}
	}
	return out, nil
}
