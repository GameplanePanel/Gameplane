package rbac

import (
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// TestStorageClassesRule checks who may read the storage a server can be placed
// on: whoever may create servers there. Cluster inventory is not needed.
func TestStorageClassesRule(t *testing.T) {
	grant := func(cluster, ns, perm string) *auth.User {
		return &auth.User{ID: 9, Username: "sam", Role: "custom", Perms: map[string]map[string]map[string]struct{}{
			cluster: {ns: {perm: {}}},
		}}
	}
	const target = "/storage-classes?namespace=gameplane-games"
	for _, tc := range []struct {
		name string
		user *auth.User
		want int
	}{
		{"servers:write in the namespace", grant(scope.DefaultCluster, "gameplane-games", "servers:write"), http.StatusNoContent},
		{"servers:read only", grant(scope.DefaultCluster, "gameplane-games", "servers:read"), http.StatusForbidden},
		{"servers:write in another namespace", grant(scope.DefaultCluster, "other", "servers:write"), http.StatusForbidden},
		{"servers:write in another cluster", grant("remote", "gameplane-games", "servers:write"), http.StatusForbidden},
	} {
		if code := themeSourceServe(t, tc.user, http.MethodGet, target); code != tc.want {
			t.Errorf("%s: code=%d, want %d", tc.name, code, tc.want)
		}
	}
}
