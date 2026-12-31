package rbac

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// The pools of a new server follow the permission of POST /servers exactly.
func TestAddressPoolChoicesMatchServerCreation(t *testing.T) {
	ns := scope.DefaultNamespace
	for _, keys := range [][]string{
		{"templates:use", "servers:create"},
		{"servers:create"},
		{"servers:write"},
		{"servers:read"},
		nil,
	} {
		for _, cl := range []string{"east", "west"} {
			u := infrastructureUser("east", ns, keys...)
			_, create := InfrastructureRoute(u, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/servers?cluster="+cl, nil))
			matched, list := InfrastructureRoute(u, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/address-pools?cluster="+cl, nil))
			if !matched || list != create {
				t.Errorf("%v on %s: matched=%v list=%v create=%v", keys, cl, matched, list, create)
			}
			if cl == "west" && list {
				t.Errorf("%v on east opened the pools of west", keys)
			}
		}
	}
}

func TestManagedNamespaceChoicesNeedTheGeneralSection(t *testing.T) {
	for _, tt := range []struct {
		method string
		ns     string
		keys   []string
		want   bool
	}{
		{"GET", "*", []string{"config:read", "config:manage"}, true},
		{"GET", "*", []string{"config:general:read", "config:general:manage"}, true},
		{"GET", "*", []string{"config:general:read"}, false},
		{"GET", "*", []string{"config:i18n:read", "config:i18n:manage"}, false},
		{"GET", "*", []string{"servers:write"}, false},
		{"GET", "games", []string{"config:read", "config:manage"}, false},
		{"PUT", "*", []string{"config:general:read", "config:general:manage"}, false},
	} {
		u := faUser(9, faLocal, tt.ns, tt.keys...)
		_, got := settingsRoute(u, httptest.NewRequestWithContext(t.Context(), tt.method, "/admin/config/general/namespaces", nil))
		if got != tt.want {
			t.Errorf("%s with %v in %s = %v, want %v", tt.method, tt.keys, tt.ns, got, tt.want)
		}
	}
}
