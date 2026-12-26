package pki

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// oldMaterial is a certificate the way an authority from before the install CA
// issued it: a common name and no identity.
func oldMaterial(t *testing.T, ca *CA, name string) Material {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{"localhost"},
		NotBefore: testNow.Add(-time.Hour), NotAfter: testNow.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return Material{
		Cert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		Key:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
		CA:   ca.Bundle(),
	}
}

func oldCA(t *testing.T) *CA {
	t.Helper()
	ca, _, _, err := NewCA("gameplane-agent-ca", testNow)
	if err != nil {
		t.Fatal(err)
	}
	return ca
}

// nameServer answers with the common name of the caller's certificate.
func nameServer(t *testing.T, server Server) string {
	t.Helper()
	config, err := server.TLSConfig()
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.TLS.PeerCertificates[0].Subject.CommonName)
	}))
	s.TLS = config
	s.StartTLS()
	t.Cleanup(s.Close)
	_, port, err := net.SplitHostPort(s.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort("localhost", port)
}

func agentRequest(server string) Request {
	return Request{
		Identity: Identity{Role: RoleAgent, Namespace: "games", Server: server}, DNSNames: []string{"localhost"},
		Serves: true, Lifetime: DefaultLifetime,
	}
}

func TestLegacyCallerReachesOldAndNewServers(t *testing.T) {
	install, old, other := newCA(t), oldCA(t), oldCA(t)
	moved := issue(t, install, agentRequest("arena"))
	listsBoth := moved
	listsBoth.CA = append(append([]byte{}, old.Bundle()...), install.Bundle()...)
	newCert := issue(t, install, caller(RoleAPI))
	parsedNew, err := load(fixed(newCert))
	if err != nil {
		t.Fatal(err)
	}
	newName := parsedNew.cert.Leaf.Subject.CommonName
	client := Client{
		Source: fixed(newCert),
		Expect: Expect{Role: RoleAgent, Namespace: "games", Server: "arena"},
		Legacy: fixed(oldMaterial(t, old, "gameplane-api")),
	}
	for name, tc := range map[string]struct {
		server Material
		want   string
	}{
		"server of the old authority":         {oldMaterial(t, old, "arena-agent"), "gameplane-api"},
		"server of the install CA":            {moved, newName},
		"server that lists both":              {listsBoth, newName},
		"another game server":                 {issue(t, install, agentRequest("lobby")), ""},
		"an unknown authority":                {oldMaterial(t, other, "arena-agent"), ""},
		"an identity from the old authority":  {issue(t, old, agentRequest("arena")), ""},
		"no identity but from the install CA": {oldMaterial(t, install, "arena-agent"), ""},
	} {
		address := nameServer(t, Server{Source: fixed(tc.server), Allowed: []Role{RoleAPI}, AllowLegacy: true})
		got, err := get(t, client, address)
		if (err == nil) != (tc.want != "") || got != tc.want {
			t.Errorf("%s: caller %q, %v; want %q", name, got, err, tc.want)
		}
	}
}

func TestLegacyServerStopsAcceptingTheOldAuthorityOnceMoved(t *testing.T) {
	install, old := newCA(t), oldCA(t)
	current := oldMaterial(t, old, "arena-agent")
	source := SourceFunc(func() (Material, error) { return current, nil })
	address := nameServer(t, Server{Source: source, Allowed: []Role{RoleAPI}, AllowLegacy: true})
	// The old caller trusts both authorities here, so that only the server
	// can be what refuses it.
	oldCaller := oldMaterial(t, old, "gameplane-api")
	oldCaller.CA = append(append([]byte{}, old.Bundle()...), install.Bundle()...)
	client := Client{Source: fixed(oldCaller), Expect: Expect{Role: RoleAgent, Namespace: "games", Server: "arena"}, Legacy: fixed(oldCaller)}
	if got, err := get(t, client, address); err != nil || got != "gameplane-api" {
		t.Fatalf("before the move: %q, %v", got, err)
	}
	current = issue(t, install, agentRequest("arena"))
	if got, err := get(t, client, address); err == nil {
		t.Fatalf("after the move the old certificate still got in as %q", got)
	}
}

func TestServerWithoutLegacyRefusesTheOldAuthority(t *testing.T) {
	install, old := newCA(t), oldCA(t)
	address, refusals := serve(t, Server{Source: fixed(issue(t, install, apiRequest())), Allowed: []Role{RoleWeb}})
	caller := oldMaterial(t, old, "gameplane-api")
	caller.CA = install.Bundle()
	config, err := Client{Source: fixed(caller), Expect: Expect{Role: RoleAPI}}.TLSConfig("localhost")
	if err != nil {
		t.Fatal(err)
	}
	// Go shows no certificate when the server does not list its authority.
	// This caller shows it anyway.
	shown := config.Certificates[0]
	config.Certificates = nil
	config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) { return &shown, nil }
	conn, err := (&tls.Dialer{Config: config}).DialContext(t.Context(), "tcp", address)
	if err == nil {
		// With TLS 1.3 the refusal arrives with the first read.
		_, err = conn.Read(make([]byte, 1))
		_ = conn.Close()
	}
	if err == nil {
		t.Fatal("let in")
	}
	if refused := <-refusals; refused.Reason != RefusedUnknownAuthority || refused.Caller != "gameplane-api" {
		t.Fatalf("refused as %+v", refused)
	}
}

func TestLegacyFiles(t *testing.T) {
	install, old := newCA(t), oldCA(t)
	address := nameServer(t, Server{Source: fixed(issue(t, install, agentRequest("arena"))), Allowed: []Role{RoleAPI}})
	dir := t.TempDir()
	files := FileSource{Cert: filepath.Join(dir, "tls.crt"), Key: filepath.Join(dir, "tls.key"), CA: filepath.Join(dir, "ca.crt")}
	client := Client{Source: fixed(issue(t, install, caller(RoleAPI))), Expect: Expect{Role: RoleAgent, Namespace: "games", Server: "arena"}, Legacy: files}
	if _, err := get(t, client, address); err != nil {
		t.Fatalf("an install without old files: %v", err)
	}
	m := oldMaterial(t, old, "gameplane-api")
	for path, data := range map[string][]byte{files.Cert: m.Cert, files.Key: []byte("broken"), files.CA: m.CA} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := get(t, client, address); err == nil {
		t.Fatal("broken old files were ignored")
	}
}
