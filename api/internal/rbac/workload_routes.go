package rbac

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// Scope administration spans multiple target namespaces on list requests and
// carries its target in the body on assignment. The handlers filter each row
// and authorize mutations in the policy transaction. This outer gate only
// admits callers with an applicable duty to the exact registered routes.
func workloadRouteCandidate(u *auth.User, method, path string) bool {
	parts := strings.Split(strings.Trim(strings.TrimPrefix(path, "/"), "/"), "/")
	var duties []string
	switch {
	case len(parts) == 1 && parts[0] == "scope-audit" && method == http.MethodGet:
		duties = []string{"audit:scope:read"}
	case len(parts) == 1 && parts[0] == "scope-bindings" && method == http.MethodGet:
		duties = []string{"bindings:read"}
	case len(parts) >= 3 && parts[0] == "users" && parts[2] == "bindings":
		if _, err := strconv.ParseInt(parts[1], 10, 64); err != nil {
			return false
		}
		switch {
		case len(parts) == 3 && method == http.MethodGet:
			duties = []string{"bindings:read"}
		case len(parts) == 3 && method == http.MethodPost:
			duties = []string{"bindings:assign"}
		case len(parts) == 4 && parts[3] == "preview" && method == http.MethodPost:
			duties = []string{"bindings:assign", "bindings:revoke"}
		case len(parts) == 5 && method == http.MethodDelete:
			duties = []string{"bindings:revoke"}
		default:
			return false
		}
	case parts[0] == "scope-roles":
		switch {
		case (len(parts) == 1 || len(parts) == 2 && parts[1] == "options") && method == http.MethodGet:
			duties = []string{"scopeRoles:read"}
		case len(parts) == 1 && method == http.MethodPost:
			duties = []string{"scopeRoles:create"}
		case len(parts) == 2 && parts[1] == "preview" && method == http.MethodPost:
			duties = []string{"scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete"}
		case len(parts) == 2 && method == http.MethodPut:
			duties = []string{"scopeRoles:edit"}
		case len(parts) == 2 && method == http.MethodDelete:
			duties = []string{"scopeRoles:delete"}
		default:
			return false
		}
	default:
		return false
	}
	if u.IsPrimaryAdmin() {
		return true
	}
	for _, byNS := range u.Perms {
		for _, keys := range byNS {
			for _, duty := range duties {
				if _, ok := keys[duty]; ok {
					return true
				}
			}
		}
	}
	return false
}
