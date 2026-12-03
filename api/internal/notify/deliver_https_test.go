package notify

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/netguard"
)

// A sink URL that is not https (for example one stored before the rule, or a
// Secret written with kubectl) fails permanently, without dialing and without
// echoing the URL.
func TestSendHTTPRefusesPlainHTTPSink(t *testing.T) {
	for _, raw := range []string{"http://hooks.example.com/private-token", "hooks.example.com/private-token"} {
		t.Run(raw, func(t *testing.T) {
			err := testNotifier().sendHTTP(context.Background(), raw, "Bearer secret", []byte(`{}`))
			if !errors.Is(err, errPermanent) || !errors.Is(err, netguard.ErrNotHTTPS) {
				t.Fatalf("err = %v, want a permanent https refusal", err)
			}
			if strings.Contains(err.Error(), "private-token") || strings.Contains(err.Error(), "secret") {
				t.Fatalf("error echoes the sink: %v", err)
			}
		})
	}
}

// The dial guard still applies to https sinks: a metadata address is refused
// at dial time and treated as permanent. (TestSendHTTPBlockedAddr's http URL
// is now refused by the https rule before the dial guard is reached.)
func TestSendHTTPSBlockedAddr(t *testing.T) {
	err := testNotifier().sendHTTP(context.Background(), "https://169.254.169.254/latest", "", nil)
	if !errors.Is(err, errPermanent) || !errors.Is(err, netguard.ErrBlockedAddr) {
		t.Fatalf("blocked addr: err = %v, want a permanent ErrBlockedAddr", err)
	}
	if strings.Contains(err.Error(), "/latest") {
		t.Fatalf("error leaks URL path: %v", err)
	}
}

// The production Notifier's client refuses plain http on its own, so a
// redirect to http cannot carry the sink credential either.
func TestNewNotifierClientIsHTTPSOnly(t *testing.T) {
	n := New(nil, nil, "gameplane-system")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://hooks.example.com/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := n.client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, netguard.ErrNotHTTPS) {
		t.Fatalf("err = %v, want netguard.ErrNotHTTPS", err)
	}
}

// A redirect to an http URL is refused by the https-only client, and the
// delivery fails permanently instead of being retried.
func TestSendHTTPRedirectToHTTPIsPermanent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://hooks.example.com/private-token", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	n := &Notifier{client: netguard.HTTPSClient(5*time.Second, netguard.IsAllowed)}
	err := n.sendHTTP(context.Background(), srv.URL, "Bearer secret", []byte(`{}`))
	if !errors.Is(err, errPermanent) || !errors.Is(err, netguard.ErrNotHTTPS) {
		t.Fatalf("err = %v, want a permanent https refusal", err)
	}
	if strings.Contains(err.Error(), "private-token") || strings.Contains(err.Error(), "secret") {
		t.Fatalf("error echoes the redirect target: %v", err)
	}
}
