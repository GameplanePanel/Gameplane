package handlers

import "github.com/GameplanePanel/gameplane/api/internal/rbac"

// A local whole-workload binding uses the same catalog eligibility rule as
// a remote one. Exact namespaces exclude cluster inventory and node duties.
func workloadPermissionsAllowed(permissions []string, exact bool) bool {
	for _, permission := range permissions {
		if !rbac.WorkloadPermissionAllowed(permission, exact) {
			return false
		}
	}
	return true
}
