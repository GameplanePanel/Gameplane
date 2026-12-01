package netguard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Production rule: only https URLs with a host pass; plain http is refused for
// every host, loopback included, and the error never echoes the URL.
func TestRequireHTTPSProductionRule(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want error
	}{
		{"https://idp.example.com/realms/x", nil},
		{"https://10.0.0.5:8443/hook?token=secret", nil},
		{"https://[::1]:6443", nil},
		{"http://idp.example.com", ErrNotHTTPS},
		{"http://127.0.0.1:8080", ErrNotHTTPS},
		{"http://[::1]:8080", ErrNotHTTPS},
		{"HTTP://idp.example.com", ErrNotHTTPS},
		{"ftp://idp.example.com", ErrNotHTTPS},
		{"10.0.0.1:6443", ErrNotHTTPS},
		{"cluster.example:6443", ErrNotHTTPS},
		{"https://", ErrNotHTTPS},
		{"https:opaque", ErrNotHTTPS},
		{"", ErrNotHTTPS},
		{"://bad", ErrNotHTTPS},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			err := requireHTTPS(tc.raw, false)
			if !errors.Is(err, tc.want) {
				t.Fatalf("requireHTTPS(%q, prod) = %v, want %v", tc.raw, err, tc.want)
			}
			if err != nil && tc.raw != "" && strings.Contains(err.Error(), tc.raw) {
				t.Fatalf("error echoes the URL: %v", err)
			}
		})
	}
}

// Test binaries may use http only to a loopback IP literal (httptest fakes);
// any other http host stays refused there too.
func TestRequireHTTPSTestBinaryLoopbackOnly(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:1234", "http://[::1]:1234"} {
		if err := requireHTTPS(raw, true); err != nil {
			t.Fatalf("requireHTTPS(%q, test) = %v, want nil", raw, err)
		}
	}
	for _, raw := range []string{"http://localhost:1234", "http://10.0.0.1", "http://idp.example.com"} {
		if err := requireHTTPS(raw, true); !errors.Is(err, ErrNotHTTPS) {
			t.Fatalf("requireHTTPS(%q, test) = %v, want ErrNotHTTPS", raw, err)
		}
	}
	if !testing.Testing() || RequireHTTPS("http://127.0.0.1:1") != nil {
		t.Fatal("RequireHTTPS must apply the test-binary loopback exception inside go test")
	}
}

type countingTransport struct{ calls int }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls++
	return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody}, nil
}

// HTTPSOnly refuses a non-https request before the inner transport runs and
// passes https requests through unchanged.
func TestHTTPSOnlyTransport(t *testing.T) {
	inner := &countingTransport{}
	tr := HTTPSOnly(inner)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://hooks.example.com/x", strings.NewReader("body"))
	if err != nil {
		t.Fatal(err)
	}
	refused, err := tr.RoundTrip(req)
	if refused != nil {
		_ = refused.Body.Close()
	}
	if !errors.Is(err, ErrNotHTTPS) || refused != nil {
		t.Fatalf("http request: resp=%v err=%v, want ErrNotHTTPS", refused, err)
	}
	if inner.calls != 0 {
		t.Fatal("refused request reached the inner transport")
	}
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, "https://hooks.example.com/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := tr.RoundTrip(req)
	if err != nil || resp.StatusCode != http.StatusNoContent || inner.calls != 1 {
		t.Fatalf("https request: resp=%v err=%v calls=%d", resp, err, inner.calls)
	}
	_ = resp.Body.Close()
	noURL, err := (httpsOnly{next: inner}).RoundTrip(&http.Request{})
	if noURL != nil {
		_ = noURL.Body.Close()
	}
	if !errors.Is(err, ErrNotHTTPS) || noURL != nil {
		t.Fatalf("request without URL: resp=%v err=%v", noURL, err)
	}
	if HTTPSOnly(nil).(httpsOnly).next != http.DefaultTransport {
		t.Fatal("HTTPSOnly(nil) must wrap http.DefaultTransport")
	}
}

// HTTPSClient refuses a redirect to a plain-http URL (a hop the caller never
// named), and still applies the address guard.
func TestHTTPSClientRefusesRedirectToHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://hooks.example.com/next", http.StatusFound)
	}))
	defer srv.Close()
	c := HTTPSClient(5*time.Second, IsAllowed)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrNotHTTPS) {
		t.Fatalf("redirect to http: err = %v, want ErrNotHTTPS", err)
	}
	req, err = http.NewRequestWithContext(t.Context(), http.MethodGet, "https://169.254.169.254/latest", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err = c.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if !errors.Is(err, ErrBlockedAddr) {
		t.Fatalf("metadata address: err = %v, want ErrBlockedAddr", err)
	}
}
