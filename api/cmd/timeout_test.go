package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestIsStreamingRequest(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		header string
		want   bool
	}{
		{"websocket upgrade", "GET", "/ws/servers/alpha/console", "websocket", true},
		{"websocket upgrade case-insensitive", "GET", "/ws/servers/alpha/console", "WebSocket", true},
		{"coalesced pod upgrade", "GET", "/ws/servers/alpha/logs/pod", "h2c, WebSocket", true},
		{"invalid websocket token", "GET", "/ws/servers/alpha/logs", "xwebsocket", false},
		{"unrelated path with upgrade", "GET", "/servers/alpha", "websocket", false},
		{"not a handshake", "POST", "/ws/servers/alpha/logs", "websocket", false},
		{"events GET", "GET", "/events", "", true},
		{"events GET with query", "GET", "/events?namespace=gameplane-games", "", true},
		{"events wrong method", "POST", "/events", "", false},
		{"unrelated path", "GET", "/servers/alpha", "", false},
		{"unrelated upgrade value", "GET", "/servers/alpha", "h2c", false},
		// F-074: large-transfer routes (isLargeTransferPath).
		{"files download GET", "GET", "/servers/a/files/download", "", true},
		{"logs download GET", "GET", "/servers/a/logs/download", "", true},
		{"capture file GET", "GET", "/servers/a:capture-file", "", true},
		{"audit export GET", "GET", "/admin/audit/export", "", true},
		{"files upload POST", "POST", "/servers/a/files/upload", "", true},
		{"files write POST", "POST", "/servers/a/files/write", "", true},
		{"mods upload POST", "POST", "/servers/a/mods/upload", "", true},
		{"mods install POST", "POST", "/servers/a/mods/install", "", true},
		{"mods install wrong method", "GET", "/servers/a/mods/install", "", false},
		{"mods install outside servers", "POST", "/other/mods/install", "", false},
		{"files download wrong method", "POST", "/servers/a/files/download", "", false},
		{"files editwrite PUT", "PUT", "/servers/a/files/editwrite", "", true},
		{"files editopen POST", "POST", "/servers/a/files/editopen", "", true},
		{"files editcommit POST", "POST", "/servers/a/files/editcommit", "", true},
		{"files editabort DELETE", "DELETE", "/servers/a/files/editabort", "", true},
		{"files editread GET is not a transfer", "GET", "/servers/a/files/editread", "", false},
		{"files editsync POST is not a transfer", "POST", "/servers/a/files/editsync", "", false},
		{"files editwrite wrong method", "POST", "/servers/a/files/editwrite", "", false},
		{"files editopen wrong method", "GET", "/servers/a/files/editopen", "", false},
		{"files editabort wrong method", "POST", "/servers/a/files/editabort", "", false},
		{"files editwrite outside /servers/", "PUT", "/other/files/editwrite", "", false},
		{"files editabort outside /servers/", "DELETE", "/other/files/editabort", "", false},
		{"files write wrong method", "GET", "/servers/a/files/write", "", false},
		{"files download outside /servers/", "GET", "/other/files/download", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, nil)
			if tc.header != "" {
				req.Header.Set("Upgrade", tc.header)
			}
			if got := isStreamingRequest(req); got != tc.want {
				t.Errorf("isStreamingRequest(%s %s, Upgrade=%q) = %v, want %v",
					tc.method, tc.path, tc.header, got, tc.want)
			}
		})
	}
}

func TestBoundedStreamsStillRecheckSession(t *testing.T) {
	for _, path := range []string{"/servers/alpha/files/read", "/servers/alpha/logs/history", "/servers/alpha/logs/pod/history", "/servers/alpha/logs/pod/tail", "/admin/system-logs/api", "/admin/system-logs/operator?follow=true"} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil)
		if !requiresRevalidation(r) {
			t.Errorf("no credential recheck on %s", path)
		}
		r.Header.Add("Upgrade", "websocket")
		requestTimeout(time.Minute)(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
			if _, ok := req.Context().Deadline(); !ok {
				t.Errorf("Upgrade header exempted %s from the normal timeout", path)
			}
		})).ServeHTTP(httptest.NewRecorder(), r)
	}
}

func TestRequestTimeout_FileWrite(t *testing.T) {
	h := requestTimeout(time.Minute)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > 30*time.Second || !isStreamingRequest(r) {
			t.Fatal("writes must be revalidated and bounded to 30 seconds")
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/servers/a/files/write", nil))
}

// TestIsUploadPath pins the bodyLimit exemption set (F-075): only the
// large-body upload routes under /servers/ skip the 1 MiB cap.
func TestIsUploadPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/servers/a/files/upload", true},
		{"/servers/a/files/write", true},
		{"/servers/a/mods/upload", true},
		{"/servers/a/files/stream", true},
		{"/servers/a/files/editwrite", true},
		{"/servers/a/files/editopen", false},
		{"/servers/a/files/editcommit", false},
		{"/servers/a/files/editread", false},
		{"/other/files/editwrite", false},
		{"/other/files/upload", false},
		{"/other/files/write", false},
		{"/other/mods/upload", false},
		{"/servers/a/files/delete", false},
		{"/servers/a/mods", false},
		{"/servers/a/files/download", false},
		{"/servers/a", false},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			if got := isUploadPath(tc.path); got != tc.want {
				t.Errorf("isUploadPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}

// TestRequestTimeout_NormalRequestCarriesDeadline proves a normal route
// still gets chi's Timeout middleware — the request context has a
// deadline, matching the real DoS protection this middleware exists for.
func TestRequestTimeout_NormalRequestCarriesDeadline(t *testing.T) {
	mw := requestTimeout(30 * time.Second)
	var sawDeadline bool
	h := mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, sawDeadline = r.Context().Deadline()
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/servers/alpha", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if !sawDeadline {
		t.Fatal("normal request context has no deadline, want chi.Timeout applied")
	}
}

// TestRequestTimeout_NormalRequestExpires proves the deadline is real: a
// handler that outlives it gets the standard 504, same as bare
// middleware.Timeout would produce.
func TestRequestTimeout_NormalRequestExpires(t *testing.T) {
	mw := requestTimeout(10 * time.Millisecond)
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(200 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/servers/alpha", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusGatewayTimeout {
		t.Fatalf("got %d, want 504 (deadline should have fired)", rr.Code)
	}
}

// TestRequestTimeout_StreamingRequestHasNoDeadline proves the two
// streaming shapes (WebSocket upgrade, /events) bypass chi.Timeout
// entirely — no deadline is imposed on their request context at all, so a
// long-lived connection is never force-closed by this middleware.
func TestRequestTimeout_StreamingRequestHasNoDeadline(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		header string
	}{
		{"websocket upgrade", "GET", "/ws/servers/alpha/console", "websocket"},
		{"events SSE", "GET", "/events", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mw := requestTimeout(10 * time.Millisecond)
			var hasDeadline bool
			h := mw(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				_, hasDeadline = r.Context().Deadline()
			}))
			req := httptest.NewRequestWithContext(context.Background(), tc.method, tc.path, nil)
			if tc.header != "" {
				req.Header.Set("Upgrade", tc.header)
			}
			h.ServeHTTP(httptest.NewRecorder(), req)
			if hasDeadline {
				t.Fatal("streaming request context has a deadline, want none")
			}
		})
	}
}

// TestRequestTimeout_StreamingRequestOutlivesTimeout proves a streaming
// handler that runs well past the configured deadline is never force
// gateway-timed-out — the exact regression this middleware fixes (SSE
// connections killed every 60s).
func TestRequestTimeout_StreamingRequestOutlivesTimeout(t *testing.T) {
	mw := requestTimeout(10 * time.Millisecond)
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(50 * time.Millisecond) // well past the configured deadline
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/events", nil)
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d, want 200 (streaming route must not be cut off at the deadline)", rr.Code)
	}
}

// Followed system logs count as streams for the metrics only: the app-wide
// timeout still ends them.
func TestIsMetricsStream(t *testing.T) {
	cases := []struct {
		name, method, path string
		want               bool
	}{
		{"followed system log", http.MethodGet, "/admin/system-logs/api?follow=true", true},
		{"system log snapshot", http.MethodGet, "/admin/system-logs/api", false},
		{"other path", http.MethodGet, "/servers?follow=true", false},
		{"stream", http.MethodGet, "/events", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			if got := isMetricsStream(req); got != tc.want {
				t.Errorf("isMetricsStream(%s %s) = %v, want %v", tc.method, tc.path, got, tc.want)
			}
		})
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/system-logs/api?follow=true", nil)
	if isStreamingRequest(req) {
		t.Error("a followed system log must keep the app-wide timeout")
	}
}
