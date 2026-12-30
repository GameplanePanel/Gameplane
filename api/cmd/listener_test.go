package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/GameplanePanel/gameplane/pki"
)

// partDir writes the certificate of one part the way its Secret is mounted.
func partDir(t *testing.T, ca *pki.CA, role pki.Role) string {
	t.Helper()
	m, err := ca.Issue(pki.Request{
		Identity: pki.Identity{Role: role, Namespace: "panel"}, DNSNames: []string{"localhost"},
		Serves: true, Calls: true, Lifetime: time.Hour,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{"tls.crt": m.Cert, "tls.key": m.Key, "ca.crt": m.CA} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func newTestCA(t *testing.T) *pki.CA {
	t.Helper()
	ca, _, _, err := pki.NewCA("gameplane-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

// startTLS serves on a free port of this machine and returns the address.
func startTLS(t *testing.T, server *http.Server) string {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = server.ServeTLS(listener, "", "") }()
	t.Cleanup(func() { _ = server.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return "https://localhost:" + port
}

// ask returns the body, or an error when the connection was refused.
func ask(t *testing.T, transport http.RoundTripper, url, forwardedFor string) (string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	if forwardedFor != "" {
		req.Header.Set("X-Forwarded-For", forwardedFor)
	}
	res, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

// clientIPHandler answers with the address the API takes for the client.
func clientIPHandler() http.Handler {
	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("::1/128")}
	return clientIP(loopback)(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, middleware.GetClientIP(req.Context()))
	}))
}

func TestMainListenerLetsInWebAndSFTPOnly(t *testing.T) {
	ca := newTestCA(t)
	server, err := newMainServer("", partDir(t, ca, pki.RoleAPI), clientIPHandler())
	if err != nil {
		t.Fatal(err)
	}
	url := startTLS(t, server)
	const browser = "203.0.113.7"

	for role, want := range map[pki.Role]string{
		// The web front end passes the browser's address on.
		pki.RoleWeb: browser,
		// Any other part names itself, whatever headers it sends.
		pki.RoleSFTP: "127.0.0.1",
	} {
		got, err := ask(t, partTransport(partDir(t, ca, role), pki.RoleAPI), url, browser)
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		if got != want {
			t.Errorf("%s: client address = %q, want %q", role, got, want)
		}
	}

	for _, role := range []pki.Role{pki.RoleOperator, pki.RoleGateway, pki.RoleAuditBridge, pki.RoleMonitoring} {
		if _, err := ask(t, partTransport(partDir(t, ca, role), pki.RoleAPI), url, ""); err == nil {
			t.Errorf("%s was let in", role)
		}
	}
	if _, err := ask(t, partTransport(partDir(t, newTestCA(t), pki.RoleWeb), pki.RoleAPI), url, ""); err == nil {
		t.Error("a certificate of another install was let in")
	}
	if n := testutil.ToFloat64(refusedCallers.WithLabelValues(string(pki.RefusedRole))); n < 4 {
		t.Errorf("refused callers counted = %v, want at least 4", n)
	}
}

func TestMainListenerAnswersNoPlainRequest(t *testing.T) {
	server, err := newMainServer("", partDir(t, newTestCA(t), pki.RoleAPI), clientIPHandler())
	if err != nil {
		t.Fatal(err)
	}
	url := startTLS(t, server)
	body, err := ask(t, http.DefaultTransport, "http://"+strings.TrimPrefix(url, "https://"), "")
	if err == nil && !strings.Contains(body, "HTTP request to an HTTPS server") {
		t.Fatalf("a plain request got %q", body)
	}
}

func TestIngressListenerNeedsNoClientCertificate(t *testing.T) {
	ca := newTestCA(t)
	server, err := newIngressServer("", partDir(t, ca, pki.RoleAPI), clientIPHandler())
	if err != nil {
		t.Fatal(err)
	}
	url := startTLS(t, server)
	config, err := pki.Client{
		Source: pki.DirSource(partDir(t, ca, pki.RoleWeb)), Expect: pki.Expect{Role: pki.RoleAPI},
	}.TLSConfig("localhost")
	if err != nil {
		t.Fatal(err)
	}
	config.Certificates = nil
	got, err := ask(t, &http.Transport{TLSClientConfig: config}, url, "203.0.113.7")
	if err != nil {
		t.Fatal(err)
	}
	if got != "203.0.113.7" {
		t.Errorf("client address = %q, want the one the Ingress controller passed on", got)
	}
}

func TestAPIDoesNotStartWithoutItsCertificate(t *testing.T) {
	if err := checkCertificate(""); err == nil || !strings.Contains(err.Error(), "--pki-dir") {
		t.Errorf("no folder: %v", err)
	}
	dir := partDir(t, newTestCA(t), pki.RoleAPI)
	if err := checkCertificate(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "tls.key")); err != nil {
		t.Fatal(err)
	}
	if err := checkCertificate(dir); err == nil || !strings.Contains(err.Error(), "tls.key") {
		t.Errorf("the message does not name the missing file: %v", err)
	}
	if _, err := newMainServer("", dir, nil); err == nil {
		t.Error("the main listener starts without a key")
	}
	if _, err := newIngressServer("", dir, nil); err == nil {
		t.Error("the Ingress listener starts without a key")
	}
}

func TestPartTransportNeverSendsInClearText(t *testing.T) {
	transport := partTransport(partDir(t, newTestCA(t), pki.RoleAPI), pki.RoleAuditBridge)
	if _, err := ask(t, transport, "http://192.0.2.1:1/", ""); err == nil || !strings.Contains(err.Error(), "https") {
		t.Fatalf("a plain address was not refused: %v", err)
	}
}

func TestCheckPorts(t *testing.T) {
	if err := checkPorts(map[string]string{"addr": ":8443", "health-addr": ":8081", "ingress-addr": "", "metrics-addr": ""}); err != nil {
		t.Error(err)
	}
	err := checkPorts(map[string]string{"addr": ":8443", "health-addr": ":8443"})
	if err == nil || !strings.Contains(err.Error(), "--addr and --health-addr") {
		t.Errorf("same port twice: %v", err)
	}
}

func TestOnIngressPort(t *testing.T) {
	if onIngressPort(context.Background()) {
		t.Error("an ordinary request counts as one of the Ingress port")
	}
}

func TestIngressPortHidesTheSFTPRoutes(t *testing.T) {
	handler := hideFromIngress(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	ingress := context.WithValue(t.Context(), ingressPort{}, true)
	for name, tc := range map[string]struct {
		ctx  context.Context
		path string
		want int
	}{
		"login on the Ingress port":    {ingress, "/sftp/v1/login", http.StatusNotFound},
		"servers on the Ingress port":  {ingress, "/sftp/v1/servers", http.StatusNotFound},
		"a user's own SFTP settings":   {ingress, "/users/me/sftp", http.StatusNoContent},
		"sign-in on the Ingress port":  {ingress, "/auth/login", http.StatusNoContent},
		"login on the mutual TLS port": {t.Context(), "/sftp/v1/login", http.StatusNoContent},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequestWithContext(tc.ctx, http.MethodPost, tc.path, http.NoBody))
		if recorder.Code != tc.want {
			t.Errorf("%s: %d, want %d", name, recorder.Code, tc.want)
		}
	}
}
