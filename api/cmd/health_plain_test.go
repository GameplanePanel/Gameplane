package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// The health port is plain, so it may say nothing but a status.
func TestHealthPortAnswersAStatusOnly(t *testing.T) {
	store, err := db.Open(t.Context(), "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	handler := newHealthServer(":0", store).Handler

	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/healthz", http.StatusOK, "ok"},
		{http.MethodGet, "/readyz", http.StatusOK, "ok"},
		{http.MethodGet, "/readyz?verbose=1", http.StatusOK, "ok"},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed, ""},
		{http.MethodDelete, "/readyz", http.StatusMethodNotAllowed, ""},
		{http.MethodGet, "/", http.StatusNotFound, ""},
		{http.MethodGet, "/metrics", http.StatusNotFound, ""},
		{http.MethodGet, "/servers", http.StatusNotFound, ""},
		{http.MethodPost, "/auth/login", http.StatusNotFound, ""},
		{http.MethodGet, "/readyz/postgres-ha", http.StatusNotFound, ""},
	} {
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, strings.NewReader("ignored")))
		if rr.Code != tc.status || rr.Body.String() != tc.body {
			t.Errorf("%s %s = %d %q, want %d %q", tc.method, tc.path, rr.Code, rr.Body.String(), tc.status, tc.body)
		}
	}

	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
	if rr.Code != http.StatusServiceUnavailable || rr.Body.String() != "not ok" {
		t.Errorf("database gone: %d %q, want 503 not ok", rr.Code, rr.Body.String())
	}
}
