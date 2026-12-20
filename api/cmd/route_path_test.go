package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestAuthorizationAndRoutingUseSamePath(t *testing.T) {
	for _, tc := range []struct {
		method, target, wantPath string
	}{
		{"GET", "/servers/arena/logs?path=%2Ffoo%3Abar", "/servers/arena/logs"},
		{"POST", "/servers/arena:shares", "/servers/arena:shares"},
		{"DELETE", "/users/3/bindings/operator/*", "/users/3/bindings/operator/*"},
		{"DELETE", "/users/3/bindings/operator/%2A", "/users/3/bindings/operator/*"},
		{"GET", "/servers/arena%2Flogs", ""},
		{"GET", "/ws/servers/arena%2flogs", ""},
		{"POST", "/servers/arena%3Ashares", ""},
		{"GET", "/servers/%61rena/logs", ""},
	} {
		t.Run(tc.target, func(t *testing.T) {
			router := chi.NewRouter()
			router.Use(canonicalRoutePath)
			var routed string
			router.MethodFunc(tc.method, "/*", func(w http.ResponseWriter, req *http.Request) {
				routed = "/" + chi.URLParam(req, "*")
				if req.URL.RawPath != "" || routed != req.URL.Path {
					t.Errorf("routing %q disagrees with %q (raw %q)", routed, req.URL.Path, req.URL.RawPath)
				}
				w.WriteHeader(http.StatusNoContent)
			})
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), tc.method, tc.target, nil))
			want := http.StatusNoContent
			if tc.wantPath == "" {
				want = http.StatusBadRequest
			}
			if w.Code != want || routed != tc.wantPath {
				t.Fatalf("status %d, route %q, want %d, %q", w.Code, routed, want, tc.wantPath)
			}
		})
	}
}
