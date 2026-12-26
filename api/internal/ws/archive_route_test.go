package ws

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func TestFileTransferChecksIdentityBeforeStartingPod(t *testing.T) {
	for _, query := range []string{"expectedUID=stale", "expectedUID=" + filesTestUID + "&expectedUID=stale"} {
		f := newFilesFixture(t, filesTestServer(nil, true), &scriptedFilesTransport{})
		r := chi.NewRouter()
		r.Get("/servers/{name}/files/archive", f.proxy.filesRoute("/files/archive", defaultBodyLimit))
		req := httptest.NewRequestWithContext(f.ctx, http.MethodGet, "/servers/alpha/files/archive?path=/file&"+query, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict || len(f.patches) != 0 || len(f.tr.paths) != 0 {
			t.Fatalf("stale selection, status %d, patches %v, upstream calls %v", rec.Code, f.patches, f.tr.paths)
		}
	}
}

func TestFileTransferRequiresScopedPolicy(t *testing.T) {
	f := newFilesFixture(t, filesTestServer(nil, true), &scriptedFilesTransport{})
	r := chi.NewRouter()
	r.Get("/servers/{name}/files/read", f.proxy.filesRoute("/files/read", defaultBodyLimit))
	ctx := access.WithRuntime(t.Context(), &access.Runtime{})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/alpha/files/read?path=/file", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(f.patches) != 0 || len(f.tr.paths) != 0 {
		t.Fatalf("missing policy, status %d, patches %v, upstream calls %v", rec.Code, f.patches, f.tr.paths)
	}
}

func TestLogsDownloadRechecksAtOpen(t *testing.T) {
	for _, path := range []string{"/logs/download", "/logs/history"} {
		t.Run(path, func(t *testing.T) {
			k := &kube.Client{}
			reg := streamTestRegistry(k)
			store, authorize := logSession(t, reg, "local", "")
			var calls atomic.Int32
			agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/targets/gs-uid"+path {
					t.Errorf("unexpected log endpoint %s", r.URL)
				}
				if err := auth.NewSessionStore(store).DeleteForUser(r.Context(), 42); err != nil {
					t.Error(err)
				}
				_, _ = w.Write([]byte("archive-bytes"))
			}))
			defer agent.Close()
			p := &proxy{k: k, transport: testDirectTransport(agent)}
			r := chi.NewRouter()
			r.Get("/servers/{name}"+path, p.agentHTTP(path))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/alpha"+path, nil)
			rec := httptest.NewRecorder()
			authorize(r).ServeHTTP(rec, req)
			if calls.Load() != 1 || rec.Code != http.StatusForbidden || rec.Body.String() == "archive-bytes" {
				t.Fatalf("revoked stream, calls %d, status %d, body %q", calls.Load(), rec.Code, rec.Body)
			}
		})
	}
}

func TestArchiveProxyBindsTargetAndPreservesSelection(t *testing.T) {
	calls := 0
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/targets/gs-uid/scoped/files/archive" || !slices.Equal(r.URL.Query()["path"], []string{"/one/a", "/two/a"}) {
			t.Errorf("archive request = %s", r.URL)
		}
		if r.Header.Get("X-Gameplane-Server-UID") != "" {
			t.Error("browser precondition leaked upstream")
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("denied"))
	}))
	defer agent.Close()
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	ctx := transferContext(t, fileSession(t, reg, "local"), "files/archive?path=%2Fone%2Fa&path=%2Ftwo%2Fa")
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	router := chi.NewRouter()
	router.Get("/servers/{name}/files/archive", p.filesRoute("/files/archive", defaultBodyLimit))
	for _, uid := range []string{"gs-uid", "previous"} {
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers/alpha/files/archive?path=%2Fone%2Fa&path=%2Ftwo%2Fa", nil)
		req.Header.Set("X-Gameplane-Server-UID", uid)
		req.Header.Set("Accept", "application/problem+json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if uid == "previous" {
			if res.Code != http.StatusConflict || res.Header().Get("Content-Type") != "application/problem+json" {
				t.Fatalf("replacement status %d", res.Code)
			}
		} else if res.Code != http.StatusForbidden || res.Body.String() != "denied" {
			t.Fatalf("denial = %d %q", res.Code, res.Body.String())
		}
	}
	if calls != 1 {
		t.Fatalf("upstream calls = %d", calls)
	}
}

func TestFileDownloadPinsBrowserSelection(t *testing.T) {
	calls := 0
	agent := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/v1/targets/gs-uid/scoped/files/download" || r.URL.Query().Get("path") != "/file" || r.URL.Query().Has("expectedUID") {
			t.Errorf("download request: %v", r.URL)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer agent.Close()
	k := &kube.Client{}
	reg := streamTestRegistry(k)
	p := &proxy{k: k, transport: testDirectTransport(agent)}
	router := chi.NewRouter()
	router.Use(fileSession(t, reg, "local"))
	router.Get("/servers/{name}/files/download", p.filesRoute("/files/download", defaultBodyLimit))
	for _, tc := range []struct {
		uid    string
		status int
	}{{"old", http.StatusForbidden}, {"gs-uid", http.StatusOK}} {
		res := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/servers/alpha/files/download?path=%2Ffile&expectedUID="+tc.uid, nil)
		router.ServeHTTP(res, req)
		if res.Code != tc.status {
			t.Errorf("UID %s returned %d", tc.uid, res.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("%d upstream calls", calls)
	}
}
