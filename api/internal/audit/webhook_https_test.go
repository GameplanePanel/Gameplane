package audit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/netguard"
)

// RequireHTTPS refuses a plain-http webhook URL to any non-loopback host,
// with no opt-in, and accepts an https one.
func TestWebhookSinkRequireHTTPS(t *testing.T) {
	for _, raw := range []string{
		"http://siem.example.com/audit",
		"http://gameplane-audit-syslog-bridge.gameplane-system.svc:8514/",
		"ftp://siem.example.com/audit",
		"://bad",
	} {
		if err := NewWebhookSink(raw, "Bearer t").RequireHTTPS(); !errors.Is(err, netguard.ErrNotHTTPS) {
			t.Errorf("RequireHTTPS(%q) = %v, want netguard.ErrNotHTTPS", raw, err)
		}
	}
	if err := NewWebhookSink("https://siem.example.com/audit", "Bearer t").RequireHTTPS(); err != nil {
		t.Fatalf("https URL refused: %v", err)
	}
}

// After RequireHTTPS, a redirect from the receiver to a plain-http URL is
// refused, so the Authorization header and the event never travel in clear.
func TestWebhookSinkRequireHTTPSRefusesRedirectToHTTP(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://siem.example.com/next", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	s := NewWebhookSink(srv.URL, "Bearer t")
	s.client.Transport = srv.Client().Transport
	if err := s.RequireHTTPS(); err != nil {
		t.Fatalf("RequireHTTPS: %v", err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := s.client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netguard.ErrNotHTTPS) {
		t.Fatalf("redirect to http: err = %v, want netguard.ErrNotHTTPS", err)
	}
}
