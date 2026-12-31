//go:build e2e

package e2e

import (
	"net/http"
	"testing"
)

// TestAPI_VersionedAddresses checks that a client of the running API can use
// the /api/v1 addresses with the same session, that they refuse a caller
// without one, and that addresses without a version stay out of /api/v1.
func TestAPI_VersionedAddresses(t *testing.T) {
	t.Parallel()

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	cli := envInstance.APIClient(t, adminUsername, adminPassword)
	defer cli.Close()

	for path, want := range map[string]int{
		"/users/me":               http.StatusOK,
		"/api/v1/users/me":        http.StatusOK,
		"/api/v1/servers":         http.StatusOK,
		"/api/v1/auth/providers":  http.StatusOK,
		"/api/v1/healthz":         http.StatusNotFound,
		"/api/v1/readyz":          http.StatusNotFound,
		"/api/v1/shares/no-token": http.StatusNotFound,
		"/api/v2/servers":         http.StatusNotFound,
	} {
		resp, body, err := cli.Get(path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s: got %d, want %d: %s", path, resp.StatusCode, want, body)
		}
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, cli.BaseURL+"/api/v1/users/me", nil)
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	// No cookie jar: this caller has no session.
	resp, err := (&http.Client{Timeout: cli.HTTP.Timeout}).Do(req)
	if err != nil {
		t.Fatalf("GET /api/v1/users/me without a session: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/users/me without a session: got %d, want 401", resp.StatusCode)
	}
}
