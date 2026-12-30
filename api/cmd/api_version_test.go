package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/handlers"
)

func TestVersionedPathStripsPrefixBeforeRouting(t *testing.T) {
	for _, tc := range []struct {
		target, wantPath string
		wantStatus       int
	}{
		{"/servers", "/servers", http.StatusNoContent},
		{"/api/v1/servers/arena/logs?path=%2Ffoo", "/servers/arena/logs", http.StatusNoContent},
		{"/api/v1/restores:upload", "/restores:upload", http.StatusNoContent},
		{"/api/v1/users/3/bindings/operator/%2A", "/users/3/bindings/operator/*", http.StatusNoContent},
		{"/api/v1/servers/arena%2Flogs", "", http.StatusBadRequest},
		// Addresses that never get a version stay unchanged, so the router answers 404.
		{"/api/v1/healthz", "/api/v1/healthz", http.StatusNoContent},
		{"/api/v1/readyz", "/api/v1/readyz", http.StatusNoContent},
		{"/api/v1/readyz/postgres-ha", "/api/v1/readyz/postgres-ha", http.StatusNoContent},
		{"/api/v1/shares", "/api/v1/shares", http.StatusNoContent},
		{"/api/v1/shares/tok_abc", "/api/v1/shares/tok_abc", http.StatusNoContent},
		{"/api/v1/auth/oidc", "/api/v1/auth/oidc", http.StatusNoContent},
		{"/api/v1/auth/oidc/callback", "/api/v1/auth/oidc/callback", http.StatusNoContent},
		{"/api/v1/sftp/v1", "/api/v1/sftp/v1", http.StatusNoContent},
		{"/api/v1/sftp/v1/tokens", "/api/v1/sftp/v1/tokens", http.StatusNoContent},
		{"/api/v1/api", "/api/v1/api", http.StatusNoContent},
		{"/api/v1/api/servers", "/api/v1/api/servers", http.StatusNoContent},
		{"/api/v1//readyz", "/api/v1//readyz", http.StatusNoContent},
		{"/api/v1/x/../readyz", "/api/v1/x/../readyz", http.StatusNoContent},
		// Anything else that is not a versioned address passes through unchanged.
		{"/api/v2/servers", "/api/v2/servers", http.StatusNoContent},
		{"/api/v1", "/api/v1", http.StatusNoContent},
		{"/api/v10/servers", "/api/v10/servers", http.StatusNoContent},
		{"/%61pi/v1/servers", "", http.StatusBadRequest},
	} {
		t.Run(tc.target, func(t *testing.T) {
			router := chi.NewRouter()
			router.Use(versionedPath(latestAPIVersion), canonicalRoutePath)
			var seen string
			router.Handle("/*", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				seen = req.URL.Path
				w.WriteHeader(http.StatusNoContent)
			}))
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.target, nil)
			wantURLPath, wantRawPath := req.URL.Path, req.URL.RawPath
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.wantStatus || seen != tc.wantPath {
				t.Fatalf("status %d, path %q, want %d, %q", w.Code, seen, tc.wantStatus, tc.wantPath)
			}
			if req.URL.Path != wantURLPath || req.URL.RawPath != wantRawPath {
				t.Errorf("original request URL changed to %q (raw %q)", req.URL.Path, req.URL.RawPath)
			}
		})
	}
}

func TestVersionedPathIsSeenByTransferChecks(t *testing.T) {
	router := chi.NewRouter()
	router.Use(versionedPath(latestAPIVersion), canonicalRoutePath)
	var large, upload bool
	router.Handle("/*", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		large = isLargeTransferPath(req.Method, req.URL.Path)
		upload = isUploadPath(req.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/servers/a/files/stream", nil)
	router.ServeHTTP(httptest.NewRecorder(), req)
	if !large || !upload {
		t.Fatalf("versioned stream upload: large transfer %t, upload %t; want both true", large, upload)
	}
}

// With a v2 released, a route that did not change runs the v1 code under
// /api/v2, and a route that did change can tell the versions apart.
func TestVersionedPathServesUnchangedRoutesInLaterVersions(t *testing.T) {
	router := chi.NewRouter()
	router.Use(versionedPath(2), canonicalRoutePath)
	router.Get("/unchanged", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("v1 code"))
	})
	router.Get("/changed", func(w http.ResponseWriter, req *http.Request) {
		if handlers.APIVersion(req.Context()) >= 2 {
			_, _ = w.Write([]byte("v2 code"))
			return
		}
		_, _ = w.Write([]byte("v1 code"))
	})
	for _, tc := range []struct {
		target, wantBody string
		wantStatus       int
	}{
		{"/unchanged", "v1 code", http.StatusOK},
		{"/api/v1/unchanged", "v1 code", http.StatusOK},
		{"/api/v2/unchanged", "v1 code", http.StatusOK},
		{"/changed", "v1 code", http.StatusOK},
		{"/api/v1/changed", "v1 code", http.StatusOK},
		{"/api/v2/changed", "v2 code", http.StatusOK},
		{"/api/v2/missing", "404 page not found\n", http.StatusNotFound},
		{"/api/v2/readyz", "404 page not found\n", http.StatusNotFound},
		{"/api/v3/unchanged", "404 page not found\n", http.StatusNotFound},
	} {
		t.Run(tc.target, func(t *testing.T) {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.target, nil))
			if w.Code != tc.wantStatus || w.Body.String() != tc.wantBody {
				t.Fatalf("got %d %q, want %d %q", w.Code, w.Body.String(), tc.wantStatus, tc.wantBody)
			}
		})
	}
}
