package audit

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// servePanicking runs one request through the middleware around a handler that
// panics, and checks that the panic still reaches the caller.
func servePanicking(t *testing.T, a *Auditor, method string) {
	t.Helper()
	h := Middleware(a)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	defer func() {
		if got := recover(); got != "boom" {
			t.Errorf("recovered = %v, want boom", got)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), method, "/servers", nil))
}

// A mutating request whose handler panics is still recorded, with status 500.
func TestMiddleware_RecordsPanickingHandler(t *testing.T) {
	s := newStore(t)
	servePanicking(t, New(s), http.MethodPost)

	if n := countEvents(t, s); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
	var status int
	var method, path string
	if err := s.DB.QueryRowContext(t.Context(),
		`SELECT status, method, path FROM audit_events`).Scan(&status, &method, &path); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if status != http.StatusInternalServerError || method != http.MethodPost || path != "/servers" {
		t.Errorf("row = %d %s %s, want 500 POST /servers", status, method, path)
	}
}

// A read whose handler panics stays out of the audit log, like any read.
func TestMiddleware_PanickingReadIsNotRecorded(t *testing.T) {
	s := newStore(t)
	servePanicking(t, New(s), http.MethodGet)

	if n := countEvents(t, s); n != 0 {
		t.Errorf("events = %d, want 0", n)
	}
}
