package main

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/pki"
)

func TestMetricsNeedTheMonitoringCertificate(t *testing.T) {
	ca := newTestCA(t)
	server, err := newMonitoredServer("", partDir(t, ca, pki.RoleAPI))
	if err != nil {
		t.Fatal(err)
	}
	address := startTLS(t, server)
	scrape := func(client *http.Client, url string) (int, string, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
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
	as := func(role pki.Role) *http.Client {
		return &http.Client{Transport: pki.Client{
			Source: pki.DirSource(partDir(t, ca, role)), Expect: pki.Expect{Role: pki.RoleAPI},
		}.Transport()}
	}

	status, body, err := scrape(as(pki.RoleMonitoring), address+"/metrics")
	if err != nil || status != http.StatusOK || !strings.Contains(body, "go_goroutines") {
		t.Errorf("a scrape: %d, %v", status, err)
	}
	if status, _, err := scrape(as(pki.RoleMonitoring), address+"/servers"); err != nil || status != http.StatusNotFound {
		t.Errorf("another path: %d, %v, want 404", status, err)
	}
	// The part that may use every route of the main port has no business here.
	if _, _, err := scrape(as(pki.RoleWeb), address+"/metrics"); err == nil {
		t.Error("the web front end's certificate was let in")
	}
	if status, _, err := scrape(http.DefaultClient, strings.Replace(address, "https://", "http://", 1)+"/metrics"); err == nil && status != http.StatusBadRequest {
		t.Errorf("a plain request got %d", status)
	}
	if _, err := newMonitoredServer("", t.TempDir()); err == nil {
		t.Error("the metrics listener started without a certificate")
	}
}
