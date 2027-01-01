package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

// partFolder writes one part's certificate as a mounted Secret.
func partFolder(t *testing.T, ca *pki.CA, role pki.Role) string {
	t.Helper()
	material, err := ca.Issue(pki.Request{
		Identity: pki.Identity{Role: role, Namespace: "gameplane-system"},
		DNSNames: []string{"localhost"}, Serves: true, Calls: true, Lifetime: 2 * time.Hour,
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, data := range map[string][]byte{pki.CertFile: material.Cert, pki.KeyFile: material.Key, pki.CAFile: material.CA} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func installCA(t *testing.T) *pki.CA {
	t.Helper()
	ca, _, _, err := pki.NewCA("test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

// start serves the receiver's listeners on free ports and returns their
// addresses by name.
func start(t *testing.T, s *server) map[string]string {
	t.Helper()
	all, err := s.listeners()
	if err != nil {
		t.Fatal(err)
	}
	addresses := map[string]string{}
	for _, l := range all {
		socket, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, _ := net.SplitHostPort(socket.Addr().String())
		addresses[l.name] = "localhost:" + port
		if l.TLSConfig != nil {
			go func() { _ = l.ServeTLS(socket, "", "") }()
		} else {
			go func() { _ = l.Serve(socket) }()
		}
		t.Cleanup(func() { _ = l.Close() })
	}
	return addresses
}

func get(t *testing.T, client *http.Client, url string) (int, string, error) {
	t.Helper()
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
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body), nil
}

func TestPartIngestTakesReportsFromTheAPIOnly(t *testing.T) {
	ca := installCA(t)
	s := newServer(config{pkiDir: partFolder(t, ca, pki.RoleTelemetryReceiver)})
	addresses := start(t, s)
	if len(addresses) != 3 {
		t.Fatalf("listeners %v, want ingest, metrics and health only", addresses)
	}
	post := func(client *http.Client, scheme string) (int, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, scheme+"://"+addresses["ingest"]+"/ingest",
			strings.NewReader(`{"version":"v0.7.0","servers":1,"templates":1}`))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	as := func(issuer *pki.CA, role pki.Role) *http.Client {
		return &http.Client{Timeout: 5 * time.Second, Transport: pki.Client{
			Source: pki.DirSource(partFolder(t, issuer, role)), Expect: pki.Expect{Role: pki.RoleTelemetryReceiver},
		}.Transport()}
	}

	if status, err := post(as(ca, pki.RoleAPI), "https"); err != nil || status != http.StatusNoContent {
		t.Fatalf("the API's report: %d, %v", status, err)
	}
	if _, err := post(as(ca, pki.RoleWeb), "https"); err == nil {
		t.Error("the web front end's certificate was let in")
	}
	if got := testutil.ToFloat64(s.refusedCallers.WithLabelValues(string(pki.RefusedRole))); got != 1 {
		t.Errorf("refused callers counted: %v, want 1", got)
	}
	if status, err := post(&http.Client{Timeout: 5 * time.Second}, "http"); err == nil && status != http.StatusBadRequest {
		t.Errorf("a plain request got %d", status)
	}
	if got := testutil.ToFloat64(s.reports.WithLabelValues("0.7.0")) + testutil.ToFloat64(s.reports.WithLabelValues("v0.7.0")); got != 1 {
		t.Errorf("reports counted: %v, want 1", got)
	}
}

func TestPartMetricsNeedTheMonitoringCertificate(t *testing.T) {
	ca := installCA(t)
	addresses := start(t, newServer(config{pkiDir: partFolder(t, ca, pki.RoleTelemetryReceiver)}))
	as := func(role pki.Role) *http.Client {
		return &http.Client{Timeout: 5 * time.Second, Transport: pki.Client{
			Source: pki.DirSource(partFolder(t, ca, role)), Expect: pki.Expect{Role: pki.RoleTelemetryReceiver},
		}.Transport()}
	}
	base := "https://" + addresses["metrics"]
	status, body, err := get(t, as(pki.RoleMonitoring), base+"/metrics")
	if err != nil || status != http.StatusOK || !strings.Contains(body, "gameplane_telemetry_") {
		t.Fatalf("a scrape: %d, %v\n%s", status, err, body)
	}
	if status, _, err := get(t, as(pki.RoleMonitoring), base+"/login"); err != nil || status != http.StatusNotFound {
		t.Errorf("another path: %d, %v, want 404", status, err)
	}
	if _, _, err := get(t, as(pki.RoleAPI), base+"/metrics"); err == nil {
		t.Error("the API's certificate was let in")
	}
}

func TestPartDashboardIsHTTPSWithItsToken(t *testing.T) {
	ca := installCA(t)
	folder := partFolder(t, ca, pki.RoleTelemetryReceiver)
	token := strings.Repeat("t", minDashboardTokenLen)
	addresses := start(t, newServer(config{pkiDir: folder, dashboardToken: token, publicSummary: true}))

	material, err := pki.DirSource(folder).Load()
	if err != nil {
		t.Fatal(err)
	}
	// A browser trusts the authority and has no certificate.
	roots, err := pki.ParseCertificates(material.CA)
	if err != nil {
		t.Fatal(err)
	}
	trusted := x509.NewCertPool()
	for _, root := range roots {
		trusted.AddCert(root)
	}
	browser := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: trusted},
	}}
	base := "https://" + addresses["dashboard"]
	for path, want := range map[string]int{"/login": http.StatusOK, "/v1/summary": http.StatusOK, "/api/v1/views": http.StatusUnauthorized, "/metrics": http.StatusNotFound} {
		if status, _, err := get(t, browser, base+path); err != nil || status != want {
			t.Errorf("%s: %d, %v, want %d", path, status, err, want)
		}
	}
	if _, _, err := get(t, browser, "https://"+addresses["ingest"]+"/v1/summary"); err == nil {
		t.Error("the ingest port answered a caller without a certificate")
	}
}

func TestPartSummaryWithoutADashboard(t *testing.T) {
	folder := partFolder(t, installCA(t), pki.RoleTelemetryReceiver)
	all, err := newServer(config{pkiDir: folder, publicSummary: true}).listeners()
	if err != nil {
		t.Fatal(err)
	}
	dashboard := all[len(all)-1]
	for path, want := range map[string]int{"/v1/summary": http.StatusOK, "/login": http.StatusNotFound} {
		answer := httptest.NewRecorder()
		dashboard.Handler.ServeHTTP(answer, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		if answer.Code != want {
			t.Errorf("%s: %d, want %d", path, answer.Code, want)
		}
	}
}

func TestPartHealthPortSaysNothingElse(t *testing.T) {
	for _, test := range []struct {
		method, path string
		status       int
		body         string
	}{
		{http.MethodGet, "/healthz", http.StatusOK, "ok"},
		{http.MethodGet, "/readyz?x=1", http.StatusOK, "ok"},
		{http.MethodPost, "/healthz", http.StatusMethodNotAllowed, ""},
		{http.MethodGet, "/metrics", http.StatusNotFound, ""},
		{http.MethodPost, "/ingest", http.StatusNotFound, ""},
	} {
		answer := httptest.NewRecorder()
		healthRoutes().ServeHTTP(answer, httptest.NewRequestWithContext(t.Context(), test.method, test.path, nil))
		if answer.Code != test.status || answer.Body.String() != test.body {
			t.Errorf("%s %s: %d %q", test.method, test.path, answer.Code, answer.Body)
		}
	}
}

func TestPartNeedsItsCertificate(t *testing.T) {
	cfg := config{pkiDir: t.TempDir()}
	if _, err := newServer(cfg).listeners(); err == nil || !strings.Contains(err.Error(), pki.CertFile) {
		t.Errorf("an empty folder: %v, want an error that names the file", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := serve(ctx, cfg); err == nil {
		t.Error("the receiver started without a certificate")
	}
}

func TestPartConfiguration(t *testing.T) {
	t.Setenv("PKI_DIR", "/pki")
	cfg := loadConfig()
	if cfg.listen != ":8443" || cfg.dashboardListen != ":8444" || cfg.healthListen != ":8081" || cfg.metricsListen != ":9090" {
		t.Errorf("addresses %q, %q, %q, %q", cfg.listen, cfg.dashboardListen, cfg.healthListen, cfg.metricsListen)
	}
	if err := cfg.validateListeners(); err != nil {
		t.Error(err)
	}
	t.Setenv("HEALTH_ADDR", ":8444")
	if err := loadConfig().validateListeners(); err == nil {
		t.Error("two listeners on one address were accepted")
	}
}
