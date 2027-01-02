package auth

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

func installCA(t *testing.T) *pki.CA {
	t.Helper()
	ca, _, _, err := pki.NewCA("gameplane-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

func issueRole(t *testing.T, ca *pki.CA, id pki.Identity) pki.Material {
	t.Helper()
	m, err := ca.Issue(pki.Request{
		Identity: id, DNSNames: []string{"localhost"}, Serves: true, Calls: true, Lifetime: time.Hour,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func agentOf(server string) pki.Identity {
	return pki.Identity{Role: pki.RoleAgent, Namespace: "games", Server: server}
}

// agentListener serves the three groups of routes the way agent/cmd does.
func agentListener(t *testing.T, dir string) string {
	t.Helper()
	caFile := filepath.Join(dir, "ca.crt")
	a, err := New(Config{ClientCAFile: caFile})
	if err != nil {
		t.Fatal(err)
	}
	config, err := ServerTLS(filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key"), caFile,
		Allow(a.Refused, pki.RoleAPI, pki.RoleOperator, pki.RoleGateway))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/console", a.Only(pki.RoleAPI)(okHandler()))
	mux.Handle("/lifecycle/stop", a.Only(pki.RoleOperator)(okHandler()))
	mux.Handle("/v1/targets/", a.Only(pki.RoleAPI, pki.RoleGateway)(okHandler()))
	srv := httptest.NewUnstartedServer(mux)
	srv.TLS = config
	srv.StartTLS()
	t.Cleanup(srv.Close)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return "https://" + net.JoinHostPort("localhost", port)
}

// status returns 0 when the connection was refused.
func status(t *testing.T, transport *http.Transport, url string) int {
	t.Helper()
	transport.DisableKeepAlives = true
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return 0
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	return response.StatusCode
}

func TestEachCallerReachesItsOwnRoutes(t *testing.T) {
	ca := installCA(t)
	dir := t.TempDir()
	server := issueRole(t, ca, agentOf("arena"))
	writeRotationBundle(t, dir, server.Cert, server.Key, server.CA)
	address := agentListener(t, dir)
	const yes, no, refused = http.StatusOK, http.StatusForbidden, 0
	for role, want := range map[pki.Role][3]int{
		pki.RoleAPI:      {yes, no, yes},
		pki.RoleOperator: {no, yes, no},
		pki.RoleGateway:  {no, no, yes},
		pki.RoleWeb:      {refused, refused, refused},
		pki.RoleAgent:    {refused, refused, refused},
	} {
		id := pki.Identity{Role: role, Namespace: "gameplane-system"}
		if role.PerServer() {
			id = agentOf("arena")
		}
		m := issueRole(t, ca, id)
		client := pki.Client{
			Source: pki.SourceFunc(func() (pki.Material, error) { return m, nil }),
			Expect: pki.Expect{Role: pki.RoleAgent, Namespace: "games", Server: "arena"},
		}
		for i, path := range []string{"/console", "/lifecycle/stop", "/v1/targets/uid/console"} {
			if got := status(t, client.Transport(), address+path); got != want[i] {
				t.Errorf("%s on %s: status %d, want %d", role, path, got, want[i])
			}
		}
	}
}

func TestOtherAuthoritiesAndServersAreRefused(t *testing.T) {
	ca, other := installCA(t), installCA(t)
	dir := t.TempDir()
	server := issueRole(t, ca, agentOf("arena"))
	writeRotationBundle(t, dir, server.Cert, server.Key, server.CA)
	url := agentListener(t, dir) + "/console"
	api := pki.Identity{Role: pki.RoleAPI, Namespace: "gameplane-system"}
	stranger := issueRole(t, other, api)
	stranger.CA = ca.Bundle()
	own := issueRole(t, ca, api)
	for name, tc := range map[string]struct {
		material pki.Material
		server   string
		want     int
	}{
		"this install's API":         {own, "arena", http.StatusOK},
		"another install's API":      {stranger, "arena", 0},
		"API that meant another one": {own, "lobby", 0},
	} {
		client := pki.Client{
			Source: pki.SourceFunc(func() (pki.Material, error) { return tc.material, nil }),
			Expect: pki.Expect{Role: pki.RoleAgent, Namespace: "games", Server: tc.server},
		}
		if got := status(t, client.Transport(), url); got != tc.want {
			t.Errorf("%s: status %d, want %d", name, got, tc.want)
		}
	}
	pair := rotationClient(tls.Certificate{}, ca.Bundle(), tls.VersionTLS13)
	if got := status(t, pair.Transport.(*http.Transport), url); got != 0 {
		t.Errorf("no certificate: status %d", got)
	}
}

// An agent goes from the old agent CA to the install CA and, on a rollback,
// back again, without a restart.
func TestAgentMovesBetweenAuthorities(t *testing.T) {
	old, ca := newRotationCA(t, 100), installCA(t)
	cert, key, _ := old.issue(t, 1, x509.ExtKeyUsageServerAuth)
	_, _, oldClient := old.issue(t, 11, x509.ExtKeyUsageClientAuth)
	dir := t.TempDir()
	writeRotationBundle(t, dir, cert, key, old.pem)
	address := agentListener(t, dir)
	trust := append(append([]byte{}, old.pem...), ca.Bundle()...)
	reach := func(path string) int {
		return status(t, rotationClient(oldClient, trust, tls.VersionTLS13).Transport.(*http.Transport), address+path)
	}
	for _, path := range []string{"/console", "/lifecycle/stop"} {
		if got := reach(path); got != http.StatusOK {
			t.Fatalf("old agent CA on %s: status %d", path, got)
		}
	}
	moved := issueRole(t, ca, agentOf("arena"))
	writeRotationBundle(t, dir, moved.Cert, moved.Key, moved.CA)
	if got := reach("/console"); got != 0 {
		t.Fatalf("old certificate after the move: status %d", got)
	}
	writeRotationBundle(t, dir, cert, key, old.pem)
	if got := reach("/console"); got != http.StatusOK {
		t.Fatalf("after the way back: status %d", got)
	}
}
