package rbac

import (
	"net/http/httptest"
	"testing"
)

// The release note routes need the same duties as the routes they belong to.
func TestModuleNotesRouteDuties(t *testing.T) {
	const installed, catalog, upgrade = "modules:installed:read", "modules:catalog:read", "modules:upgrade"
	for _, tc := range []struct {
		method, path string
		keys         []string
		want         bool
	}{
		{"GET", "/modules/arena/changelog", []string{installed}, true},
		{"GET", "/modules/arena/changelog", []string{catalog}, false},
		{"GET", "/modules/catalog/arena/changelog", []string{catalog}, true},
		{"GET", "/modules/catalog/arena/changelog", []string{installed}, false},
		{"GET", "/modules/arena/update", []string{installed}, true},
		{"GET", "/modules/arena/update", []string{upgrade}, false},
		{"POST", "/modules/arena/update", []string{installed, catalog}, false},
		{"POST", "/modules/arena/update", []string{upgrade, installed, catalog}, true},
		{"POST", "/modules/arena/changelog", []string{upgrade, installed, catalog}, false},
	} {
		route := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path+"?cluster=west", nil)
		if _, allowed := InfrastructureRoute(infrastructureUser("west", "*", tc.keys...), route); allowed != tc.want {
			t.Errorf("%s %s with %v: %v, want %v", tc.method, tc.path, tc.keys, allowed, tc.want)
		}
		if _, allowed := InfrastructureRoute(infrastructureUser("east", "*", tc.keys...), route); allowed {
			t.Errorf("%s %s: allowed with rights on another cluster", tc.method, tc.path)
		}
	}
}
