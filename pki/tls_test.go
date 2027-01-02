package pki

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fixed(m Material) Source { return SourceFunc(func() (Material, error) { return m, nil }) }

func caller(role Role) Request {
	id := Identity{Role: role, Namespace: "system"}
	if role.PerServer() {
		id.Server = "arena"
	}
	return Request{Identity: id, Calls: true, Lifetime: DefaultLifetime}
}

// serve starts an HTTPS server and returns its address and the refusals.
func serve(t *testing.T, server Server) (string, chan *RefusedError) {
	t.Helper()
	refusals := make(chan *RefusedError, 10)
	server.OnRefused = func(r *RefusedError) { refusals <- r }
	config, err := server.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := Caller(r.TLS)
		if err != nil {
			t.Errorf("request without a caller: %v", err)
		}
		_, _ = io.WriteString(w, string(id.Role))
	}))
	s.TLS = config
	s.StartTLS()
	t.Cleanup(s.Close)
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	_, port, err := net.SplitHostPort(u.Host)
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort("localhost", port), refusals
}

func get(t *testing.T, client Client, address string) (string, error) {
	t.Helper()
	transport := client.Transport()
	transport.DisableKeepAlives = true
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+address, nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := (&http.Client{Transport: transport, Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	return string(body), err
}

func TestServerLetsInOnlyTheListedRoles(t *testing.T) {
	ca := newCA(t)
	address, refusals := serve(t, Server{Source: fixed(issue(t, ca, apiRequest())), Allowed: []Role{RoleWeb, RoleSFTP}})
	trusting := func(m Material) Source {
		m.CA = ca.Bundle()
		return fixed(m)
	}
	expired := caller(RoleWeb)
	expired.Lifetime = time.Hour
	old, err := ca.Issue(expired, testNow.Add(-48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		source Source
		want   Refusal
		named  string
	}{
		"web":              {fixed(issue(t, ca, caller(RoleWeb))), "", ""},
		"operator":         {fixed(issue(t, ca, caller(RoleOperator))), RefusedRole, "part/operator"},
		"agent":            {fixed(issue(t, ca, caller(RoleAgent))), RefusedRole, "server/arena/part/agent"},
		"another CA's web": {trusting(issue(t, newCA(t), caller(RoleWeb))), RefusedUnknownAuthority, "part/web"},
		"expired web":      {fixed(old), RefusedExpired, "part/web"},
	} {
		body, err := get(t, Client{Source: tc.source, Expect: Expect{Role: RoleAPI}}, address)
		if tc.want == "" {
			if err != nil || body != "web" {
				t.Errorf("%s: %q, %v", name, body, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: let in", name)
			continue
		}
		refused := <-refusals
		if refused.Reason != tc.want || !strings.Contains(refused.Caller, tc.named) || !strings.Contains(refused.Error(), string(tc.want)) {
			t.Errorf("%s: refused as %+v, want %s naming %s", name, refused, tc.want, tc.named)
		}
	}
}

func TestServerRefusesACallerWithoutACertificate(t *testing.T) {
	ca := newCA(t)
	address, refusals := serve(t, Server{Source: fixed(issue(t, ca, apiRequest())), Allowed: []Role{RoleWeb}})
	current, err := load(fixed(issue(t, ca, caller(RoleWeb))))
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, RootCAs: current.pool}}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+address, nil)
	if err != nil {
		t.Fatal(err)
	}
	if response, err := (&http.Client{Transport: transport}).Do(request); err == nil {
		_ = response.Body.Close()
		t.Fatal("let in")
	}
	if refused := <-refusals; refused.Reason != RefusedNoCertificate || refused.Caller != "" {
		t.Fatalf("refused as %+v", refused)
	}
}

func TestClientRefusesTheWrongServer(t *testing.T) {
	ca := newCA(t)
	agent := caller(RoleAgent)
	agent.Serves, agent.DNSNames = true, []string{"localhost"}
	address, _ := serve(t, Server{Source: fixed(issue(t, ca, agent)), Allowed: []Role{RoleAPI}})
	source := fixed(issue(t, ca, apiRequest()))
	for name, tc := range map[string]struct {
		expect Expect
		ok     bool
	}{
		"the meant server":  {Expect{RoleAgent, "system", "arena"}, true},
		"another server":    {Expect{RoleAgent, "system", "lobby"}, false},
		"another namespace": {Expect{RoleAgent, "games", "arena"}, false},
		"another role":      {Expect{RoleCapture, "system", "arena"}, false},
	} {
		if _, err := get(t, Client{Source: source, Expect: tc.expect}, address); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	conn, err := Client{Source: source, Expect: Expect{RoleAgent, "system", "arena"}}.DialTLS(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	if got := conn.(*tls.Conn).ConnectionState().NegotiatedProtocol; got != "http/1.1" {
		t.Errorf("DialTLS negotiated %q", got)
	}
	_ = conn.Close()
	if _, err := (Client{Source: source}).DialTLS(t.Context(), "tcp", "no-port"); err == nil {
		t.Error("dialed an address without a port")
	}
}

// A renewed certificate and a new CA count for the next connection, without
// a restart, and broken material never falls back to the old one.
func TestServerFollowsItsSource(t *testing.T) {
	first, second := newCA(t), newCA(t)
	var current atomic.Pointer[Material]
	set := func(m Material) { current.Store(&m) }
	set(issue(t, first, apiRequest()))
	address, _ := serve(t, Server{
		Source:  SourceFunc(func() (Material, error) { return *current.Load(), nil }),
		Allowed: []Role{RoleWeb},
	})
	oldWeb := Client{Source: fixed(issue(t, first, caller(RoleWeb))), Expect: Expect{Role: RoleAPI}}
	newWeb := Client{Source: fixed(issue(t, second, caller(RoleWeb))), Expect: Expect{Role: RoleAPI}}
	check := func(when string, old, renewed bool) {
		t.Helper()
		if _, err := get(t, oldWeb, address); (err == nil) != old {
			t.Errorf("%s: caller of the first CA: %v", when, err)
		}
		if _, err := get(t, newWeb, address); (err == nil) != renewed {
			t.Errorf("%s: caller of the second CA: %v", when, err)
		}
	}
	check("before", true, false)
	set(issue(t, second, apiRequest()))
	check("after a new CA", false, true)
	set(Material{Cert: []byte("half written")})
	check("with broken material", false, false)
}

// A library's listener starts before the issuer wrote the first certificate.
func TestConfiguredListenerWaitsForItsCertificate(t *testing.T) {
	ca := newCA(t)
	var current atomic.Pointer[Material]
	current.Store(&Material{})
	config := &tls.Config{MinVersion: tls.VersionTLS12}
	Server{
		Source:  SourceFunc(func() (Material, error) { return *current.Load(), nil }),
		Allowed: []Role{RoleMonitoring},
	}.Configure(config)
	if config.MinVersion != tls.VersionTLS13 {
		t.Errorf("minimum version is %x, want TLS 1.3", config.MinVersion)
	}
	if certificate, err := config.GetCertificate(nil); err == nil {
		t.Errorf("a certificate without a chosen configuration: %v", certificate)
	}

	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "metrics")
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() { _ = server.Serve(tls.NewListener(listener, config)) }()
	t.Cleanup(func() { _ = server.Close() })
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	address := net.JoinHostPort("localhost", port)

	scrape := func(role Role) (string, error) {
		return get(t, Client{Source: fixed(issue(t, ca, caller(role))), Expect: Expect{Role: RoleAPI}}, address)
	}
	if _, err := scrape(RoleMonitoring); err == nil {
		t.Error("answered before it had a certificate")
	}
	material := issue(t, ca, apiRequest())
	current.Store(&material)
	if body, err := scrape(RoleMonitoring); err != nil || body != "metrics" {
		t.Errorf("with a certificate: %q, %v", body, err)
	}
	if _, err := scrape(RoleWeb); err == nil {
		t.Error("answered a part that is not allowed")
	}
}

func TestBrowserPortAsksForNoCertificate(t *testing.T) {
	ca := newCA(t)
	m := issue(t, ca, apiRequest())
	config, err := BrowserTLSConfig(fixed(m))
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.NotFoundHandler())
	s.TLS = config
	s.StartTLS()
	defer s.Close()
	current, err := load(fixed(m))
	if err != nil {
		t.Fatal(err)
	}
	dialer := tls.Dialer{Config: &tls.Config{MinVersion: tls.VersionTLS13, ServerName: "localhost", RootCAs: current.pool}}
	conn, err := dialer.DialContext(t.Context(), "tcp", s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Close()
	if _, err := BrowserTLSConfig(fixed(Material{})); err == nil {
		t.Error("configured without a certificate")
	}
}

func TestDirSourceReadsOneGeneration(t *testing.T) {
	ca := newCA(t)
	dir := t.TempDir()
	write := func(folder string, m Material) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, folder), 0o700); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string][]byte{CertFile: m.Cert, KeyFile: m.Key, CAFile: m.CA} {
			if err := os.WriteFile(filepath.Join(dir, folder, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	source := DirSource(dir)
	if err := Check(source); err == nil || !strings.Contains(err.Error(), CertFile) {
		t.Fatalf("empty folder: %v, want the missing file named", err)
	}
	first := issue(t, ca, apiRequest())
	write(".", first)
	if m, err := source.Load(); err != nil || string(m.Cert) != string(first.Cert) {
		t.Fatalf("plain folder: %v", err)
	}
	second := issue(t, ca, apiRequest())
	write("..g2", second)
	if err := os.Symlink("..g2", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	if m, err := source.Load(); err != nil || string(m.Key) != string(second.Key) || string(m.Cert) != string(second.Cert) {
		t.Fatalf("mounted folder: %v", err)
	}
	gone := SourceFunc(func() (Material, error) { return Material{}, errors.New("gone") })
	if _, err := (Server{Source: gone}).TLSConfig(); err == nil {
		t.Fatal("a server was configured without a certificate")
	}
}
