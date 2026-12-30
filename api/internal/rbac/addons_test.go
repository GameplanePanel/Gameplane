package rbac

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// TestAllow_Addons pins GET /admin/addons (spec 058) to administrators: the
// list says which optional parts a cluster runs, so it falls under the
// /admin catch-all and no narrower permission opens it.
func TestAllow_Addons(t *testing.T) {
	store := migratedStore(t)
	users := map[string]*auth.User{
		RoleViewer:   userForRole(t, store, RoleViewer),
		RoleOperator: userForRole(t, store, RoleOperator),
		RoleAdmin:    userForRole(t, store, RoleAdmin),
	}
	cases := []struct {
		role, method string
		want         bool
	}{
		{RoleViewer, "GET", false},
		{RoleOperator, "GET", false},
		{RoleAdmin, "GET", true},
		{RoleViewer, "POST", false},
		{RoleOperator, "DELETE", false},
	}
	for _, tc := range cases {
		if got := allow(users[tc.role], tc.method, "/admin/addons", scope.DefaultCluster, scope.DefaultNamespace); got != tc.want {
			t.Errorf("allow(%s, %s, /admin/addons) = %v, want %v", tc.role, tc.method, got, tc.want)
		}
	}
	if allow(nil, "GET", "/admin/addons", scope.DefaultCluster, scope.DefaultNamespace) {
		t.Error("a request without a user may list add-ons")
	}
	// Delegated settings permissions do not open it either.
	delegate := faUser(9, faLocal, "*", "config:read", "config:manage", "config:i18n:read")
	if allow(delegate, "GET", "/admin/addons", scope.DefaultCluster, scope.DefaultNamespace) {
		t.Error("config permissions alone may list add-ons")
	}
}
