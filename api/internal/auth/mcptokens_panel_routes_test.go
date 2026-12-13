package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// mcptPanelToolPaths are the read routes the mcp-server panel-only tools use
// (mcp-server internal/panel/views.go). Each must pass the guard.
var mcptPanelToolPaths = []string{
	"/servers/alpha/status",
	"/servers/alpha/capabilities",
	"/servers/alpha/access",
	"/servers/alpha/template",
	"/servers/alpha/players",
	"/servers/alpha/players/banned",
	"/servers/alpha/players/operators",
	"/servers/alpha/players/whitelist",
	"/servers/alpha/mods",
	"/servers/alpha/mods/updates",
	"/servers/alpha/logs/history",
	"/servers/alpha/logs/pod/history",
	"/servers/alpha:captures",
	"/cluster",
	"/cluster/info",
	"/cluster/stats",
	"/fleet/inventory",
	"/fleet/placements",
	"/backup-destinations",
	"/backup-destinations/s3-main",
	"/dns/zones",
	"/dns/zones/example.org",
	"/dns/zones/example.org/records",
	"/admin/audit",
	"/admin/audit/verify",
	"/admin/installation",
	"/roles",
	"/roles/permissions",
	"/users",
	"/users/7/bindings",
}

func TestMCPTokenGuard_AllowsPanelToolRoutes(t *testing.T) {
	_, ss := mcptSetup(t)
	for _, path := range mcptPanelToolPaths {
		called := false
		h := ss.MCPTokenGuard(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			called = true
			w.WriteHeader(http.StatusOK)
		}))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, mcptGuardRequest(t, http.MethodGet, path, 7101))
		if !called || rr.Code != http.StatusOK {
			t.Errorf("GET %s: code=%d called=%v, want passthrough", path, rr.Code, called)
		}
	}
}

// TestMCPTokenGuard_RefusesRoutesNextToPanelToolRoutes checks that routes
// close to the new patterns, which start pods, download, stream, write or
// return credentials, stay refused.
func TestMCPTokenGuard_RefusesRoutesNextToPanelToolRoutes(t *testing.T) {
	_, ss := mcptSetup(t)
	cases := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/servers/alpha/modpack"},
		{http.MethodGet, "/servers/alpha/files/list"},
		{http.MethodGet, "/servers/alpha/files/read"},
		{http.MethodGet, "/servers/alpha:capture"},
		{http.MethodGet, "/servers/alpha:capture-file"},
		{http.MethodGet, "/servers/alpha:tunnel-credentials"},
		{http.MethodGet, "/servers/alpha/logs/download"},
		{http.MethodGet, "/servers/alpha/mods/registry/search"},
		{http.MethodGet, "/servers/alpha/mods/ids"},
		{http.MethodGet, "/servers/alpha/players/kick"},
		{http.MethodPost, "/servers/alpha/players/ban"},
		{http.MethodPost, "/servers/alpha/mods/install"},
		{http.MethodDelete, "/servers/alpha/mods"},
		{http.MethodPost, "/servers/alpha/actions/run"},
		{http.MethodGet, "/backups/b1:download"},
		{http.MethodGet, "/admin/audit/export"},
		{http.MethodGet, "/admin/registries/curseforge/share"},
		{http.MethodGet, "/users/7/mcp-tokens"},
		{http.MethodGet, "/users/7/sftp"},
		{http.MethodGet, "/users/me/preferences"},
		{http.MethodGet, "/users/7/bindings/extra"},
		{http.MethodPost, "/dns/zones/example.org/records"},
		{http.MethodPost, "/dns/zones/example.org/import"},
		{http.MethodGet, "/cluster/kubeconfig"},
		{http.MethodGet, "/fleet/servers"},
		{http.MethodGet, "/events"},
		{http.MethodPut, "/backup-destinations/s3-main"},
		{http.MethodGet, "/roles/admin"},
	}
	for _, tc := range cases {
		called := false
		h := ss.MCPTokenGuard(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			called = true
		}))
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, mcptGuardRequest(t, tc.method, tc.path, 7102))
		if rr.Code != http.StatusForbidden || called {
			t.Errorf("%s %s: code=%d called=%v, want 403 without reaching the handler", tc.method, tc.path, rr.Code, called)
		}
	}
}
