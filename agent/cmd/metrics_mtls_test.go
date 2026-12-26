package main

import (
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
)

func agentTestMaterial(t *testing.T, ca *pki.CA, id pki.Identity) pki.Source {
	t.Helper()
	material, err := ca.Issue(pki.Request{
		Identity: id, DNSNames: []string{"localhost"}, Serves: true, Calls: !id.Role.PerServer(), Lifetime: time.Hour,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return pki.SourceFunc(func() (pki.Material, error) { return material, nil })
}

func TestMetricsNeedTheMonitoringCertificate(t *testing.T) {
	ca, _, _, err := pki.NewCA("gameplane-ca", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	self := pki.Identity{Role: pki.RoleAgent, Namespace: "games", Server: "mc"}
	refused := make(chan pki.Refusal, 4)
	server, err := newMonitoredServer("", agentTestMaterial(t, ca, self), func(e *pki.RefusedError) { refused <- e.Reason })
	if err != nil {
		t.Fatal(err)
	}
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

	scrape := func(role pki.Role) (int, string, error) {
		client := &http.Client{Transport: pki.Client{
			Source: agentTestMaterial(t, ca, pki.Identity{Role: role, Namespace: "gameplane-system"}),
			Expect: pki.Expect{Role: self.Role, Namespace: self.Namespace, Server: self.Server},
		}.Transport()}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost:"+port+"/metrics", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, "", err
		}
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body), err
	}
	if status, body, err := scrape(pki.RoleMonitoring); err != nil || status != http.StatusOK || !strings.Contains(body, "go_goroutines") {
		t.Errorf("a scrape: %d, %v", status, err)
	}
	// The API opens the console on the control port, but reads no metrics.
	if _, _, err := scrape(pki.RoleAPI); err == nil {
		t.Error("the API's certificate was let in")
	}
	select {
	case reason := <-refused:
		if reason != pki.RefusedRole {
			t.Errorf("refused for %q, want %q", reason, pki.RefusedRole)
		}
	case <-time.After(5 * time.Second):
		t.Error("the refused caller was not reported")
	}
}
