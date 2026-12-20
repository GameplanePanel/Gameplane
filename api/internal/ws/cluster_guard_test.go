package ws

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// TestRejectRemoteCluster_TableDriven is the guard's core logic in
// isolation: a non-local ?cluster= selector must 501 before the wrapped
// handler ever runs; an absent, blank, or explicitly-local selector must
// reach it.
func TestRejectRemoteCluster_TableDriven(t *testing.T) {
	cases := []struct {
		name       string
		query      string
		wantCalled bool
		wantCode   int
	}{
		{"no cluster param", "", true, http.StatusOK},
		{"explicit local cluster", "?cluster=local", true, http.StatusOK},
		{"blank cluster param trims to empty", "?cluster=%20%20", true, http.StatusOK},
		{"remote cluster", "?cluster=remote-1", false, http.StatusNotImplemented},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var called bool
			h := rejectRemoteCluster(func(w http.ResponseWriter, _ *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/alpha/status"+tc.query, nil)
			rr := httptest.NewRecorder()
			h(rr, req)
			if called != tc.wantCalled {
				t.Errorf("handler called = %v, want %v", called, tc.wantCalled)
			}
			if rr.Code != tc.wantCode {
				t.Errorf("code = %d, want %d", rr.Code, tc.wantCode)
			}
			if !tc.wantCalled && !strings.Contains(rr.Body.String(), httperr.RemoteClusterNotImplemented) {
				t.Errorf("body = %q, want it to contain %q", rr.Body.String(), httperr.RemoteClusterNotImplemented)
			}
		})
	}
}

// Legacy status and action mounts without a configured gateway reject a
// remote selection. File and content routes first require live admission.
func TestMount_RejectsNonLocalCluster(t *testing.T) {
	r := chi.NewRouter()
	Mount(r, nil, "", "", "")
	cases := []struct{ method, path string }{
		{"POST", "/servers/alpha/actions/run"},
		{"GET", "/servers/alpha/status"},
	}
	for _, tc := range cases {
		rr := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path+"?cluster=remote-1", nil)
		r.ServeHTTP(rr, req)
		if rr.Code != http.StatusNotImplemented {
			t.Errorf("%s %s?cluster=remote-1: got %d, want 501", tc.method, tc.path, rr.Code)
		}
		if !strings.Contains(rr.Body.String(), httperr.RemoteClusterNotImplemented) {
			t.Errorf("%s %s?cluster=remote-1: body = %q, want it to contain %q", tc.method, tc.path, rr.Body.String(), httperr.RemoteClusterNotImplemented)
		}
	}
}

// TestMount_LocalClusterStillReachesHandler proves the guard doesn't
// regress the single-cluster (and explicit-local) case: the request must
// still reach the proxy handler, which then answers its own dev-mode 503
// (no mTLS material configured) — never the guard's 501.
func TestMount_LocalClusterStillReachesHandler(t *testing.T) {
	r := chi.NewRouter()
	Mount(r, nil, "", "", "")
	for _, q := range []string{"", "?cluster=local"} {
		rr := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/alpha/status"+q, nil)
		r.ServeHTTP(rr, req)
		if rr.Code != http.StatusServiceUnavailable {
			t.Errorf("query=%q: got %d, want 503 (reached the proxy handler)", q, rr.Code)
		}
	}
}

func TestMountedTransfersRequireDispatchBeforeBackendLookup(t *testing.T) {
	reg := streamTestRegistry(&kube.Client{})
	r := chi.NewRouter()
	Mount(r, reg, "", "", "", AgentGatewayOptions{Namespace: "control"})
	for _, route := range []struct{ method, path string }{
		{"GET", "files/list"}, {"GET", "files/download"}, {"GET", "files/archive"},
		{"POST", "files/create"}, {"POST", "files/rename"}, {"PUT", "files/stream"},
		{"GET", "mods"}, {"POST", "mods/install"}, {"POST", "mods/upload"}, {"DELETE", "mods"},
	} {
		for _, q := range []string{"", "?cluster=local", "?cluster=missing"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), route.method, "/servers/alpha/"+route.path+q, nil)
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("unbound %s %s%s returned %d", route.method, route.path, q, rec.Code)
			}
		}
	}
}

func TestMountedStreamsRequireServerDispatch(t *testing.T) {
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	r := chi.NewRouter()
	Mount(r, reg, "", "", "")
	for _, path := range []string{
		"/ws/servers/alpha/logs", "/ws/servers/alpha/logs/pod", "/ws/servers/alpha/console", "/ws/servers/alpha/console-pty",
		"/servers/alpha/logs/history", "/servers/alpha/logs/pod/history", "/servers/alpha/logs/download",
	} {
		for _, query := range []string{"", "?cluster=remote-1"} {
			rec := httptest.NewRecorder()
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+query, nil)
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("unbound %s%s returned %d", path, query, rec.Code)
			}
		}
	}
}

func TestMountedPodStreamsResolveOnlyAuthorizedClients(t *testing.T) {
	reg := streamTestRegistry(&kube.Client{})
	_, authorize := logSession(t, reg, "local", `[{"action":"server.view"},{"action":"logs.live"},{"action":"console.send"}]`)
	r := chi.NewRouter()
	r.Use(authorize)
	mountAttach(r, reg)
	mountPodLogs(r, reg)
	for _, path := range []string{"/ws/servers/alpha/console-pty", "/ws/servers/alpha/logs/pod"} {
		for _, tc := range []struct {
			query string
			want  int
		}{
			// A plain HTTP request reaches the upgrade check only on the authorized target.
			{"", http.StatusUpgradeRequired},
			{"?cluster=remote-1", http.StatusNotFound},
		} {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path+tc.query, nil))
			if rec.Code != tc.want {
				t.Errorf("%s%s returned %d, want %d", path, tc.query, rec.Code, tc.want)
			}
		}
	}
}
