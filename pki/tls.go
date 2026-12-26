package pki

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"time"
)

// Refusal says why a caller was turned away. It is the "reason" label of
// gameplane_tls_refused_callers_total.
type Refusal string

// The reasons of contracts/identities.md.
const (
	RefusedNoCertificate    Refusal = "no_certificate"
	RefusedUnknownAuthority Refusal = "unknown_authority"
	RefusedExpired          Refusal = "expired"
	RefusedRole             Refusal = "role_not_allowed"
)

// RefusedError is the handshake error of a caller that was turned away.
type RefusedError struct {
	Reason Refusal
	// Caller is the name in the certificate: its identity or, without one,
	// its common name. It is empty without a certificate and is not verified
	// when Reason is RefusedUnknownAuthority or RefusedExpired.
	Caller string
}

func (e *RefusedError) Error() string {
	if e.Caller == "" {
		return "caller refused: " + string(e.Reason)
	}
	return fmt.Sprintf("caller %q refused: %s", e.Caller, e.Reason)
}

// Server says who may call a port.
type Server struct {
	Source Source
	// Allowed are the roles let in. An empty list lets nobody in.
	Allowed []Role
	// OnRefused is told about every refused caller, to log and count it. It
	// may be nil and must not block.
	OnRefused func(*RefusedError)
	// AllowLegacy is for the parts that were served by an old authority before
	// the install CA existed, in the transition release only. While the part's
	// own certificate carries no identity it accepts every certificate of its
	// authority, as before the upgrade. Once it holds a certificate of the
	// install CA, the field has no effect.
	AllowLegacy bool
}

// TLSConfig returns the configuration of a port that needs a client
// certificate. The caller is checked in the handshake, so a refused one never
// gets to send a request. It fails when there is no usable certificate now.
func (s Server) TLSConfig() (*tls.Config, error) {
	if err := Check(s.Source); err != nil {
		return nil, err
	}
	base := serverConfig()
	s.Configure(base)
	return base, nil
}

// Configure does the same to a configuration that a library made for its own
// listener, and does not need a certificate yet: until there is one, every
// handshake fails.
func (s Server) Configure(base *tls.Config) {
	s.Allowed = slices.Clone(s.Allowed)
	base.MinVersion = tls.VersionTLS13
	base.SessionTicketsDisabled = true
	base.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return nil, errors.New("no certificate was chosen for this connection")
	}
	if s.AllowLegacy {
		// This is only the floor for reading the greeting; the configuration
		// chosen below sets the version that is negotiated.
		base.MinVersion = tls.VersionTLS12
	}
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		current, err := load(s.Source)
		if err != nil {
			return nil, err
		}
		config := serverConfig()
		config.Certificates = []tls.Certificate{current.cert}
		config.ClientCAs = current.pool
		if s.AllowLegacy {
			config.MinVersion = tls.VersionTLS12
		}
		s.Guard(config)
		return config, nil
	}
}

// Guard adds the check of the caller to a configuration that already holds the
// part's certificate and the callers' authorities. Source is not used.
func (s Server) Guard(config *tls.Config) {
	if s.AllowLegacy && !hasIdentity(config) {
		config.ClientAuth = tls.RequireAndVerifyClientCert
		return
	}
	config.MinVersion = max(config.MinVersion, tls.VersionTLS13)
	// The callers' authorities are announced so that a caller with two
	// certificates can choose. The certificate itself is verified below
	// and not by crypto/tls, which gives no way to count a refusal.
	config.ClientAuth = tls.RequestClientCert
	roots := config.ClientCAs
	config.VerifyConnection = func(state tls.ConnectionState) error {
		refused := admit(state.PeerCertificates, roots, s.Allowed)
		if refused == nil {
			return nil
		}
		if s.OnRefused != nil {
			s.OnRefused(refused)
		}
		return refused
	}
}

func hasIdentity(config *tls.Config) bool {
	if len(config.Certificates) == 0 {
		return false
	}
	_, err := IdentityOf(config.Certificates[0].Leaf)
	return err == nil
}

// BrowserTLSConfig returns the configuration of a port people reach through
// an Ingress controller: HTTPS without a client certificate (OD-3). It takes
// TLS 1.2 too, which some controllers in use still speak at most.
func BrowserTLSConfig(src Source) (*tls.Config, error) {
	if err := Check(src); err != nil {
		return nil, err
	}
	config := serverConfig()
	config.MinVersion = tls.VersionTLS12
	config.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		current, err := load(src)
		if err != nil {
			return nil, err
		}
		return &current.cert, nil
	}
	return config, nil
}

func serverConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		NextProtos: []string{"h2", "http/1.1"},
		// A resumed session would skip the check against current trust.
		SessionTicketsDisabled: true,
	}
}

// admit verifies a caller's certificate and its role.
func admit(certs []*x509.Certificate, roots *x509.CertPool, allowed []Role) *RefusedError {
	if len(certs) == 0 {
		return &RefusedError{Reason: RefusedNoCertificate}
	}
	leaf := certs[0]
	caller := leaf.Subject.CommonName
	id, idErr := IdentityOf(leaf)
	if idErr == nil {
		caller = id.String()
	}
	intermediates := x509.NewCertPool()
	for _, cert := range certs[1:] {
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}); err != nil {
		reason := RefusedUnknownAuthority
		if invalid, ok := errors.AsType[x509.CertificateInvalidError](err); ok && invalid.Reason == x509.Expired {
			reason = RefusedExpired
		}
		return &RefusedError{Reason: reason, Caller: caller}
	}
	if idErr != nil || !slices.Contains(allowed, id.Role) {
		return &RefusedError{Reason: RefusedRole, Caller: caller}
	}
	return nil
}

// Caller returns who is on the other end of a connection accepted with
// Server.TLSConfig.
func Caller(state *tls.ConnectionState) (Identity, error) {
	if state == nil || len(state.PeerCertificates) == 0 {
		return Identity{}, ErrNoIdentity
	}
	return IdentityOf(state.PeerCertificates[0])
}

// Expect is the part a caller means to reach. Namespace and Server are
// compared for per-server roles only.
type Expect struct {
	Role      Role
	Namespace string
	Server    string
}

func (e Expect) check(state tls.ConnectionState) error {
	id, err := Caller(&state)
	if err != nil {
		return err
	}
	if id.Role != e.Role || id.Role.PerServer() && (id.Namespace != e.Namespace || id.Server != e.Server) {
		return fmt.Errorf("reached %s instead of role %s (namespace %q, server %q)", id, e.Role, e.Namespace, e.Server)
	}
	return nil
}

// Client says whom a part calls, and with which certificate.
type Client struct {
	Source Source
	Expect Expect
	// Legacy is the certificate and authority from before the install CA, for
	// callers of parts that may still be served by the old authority. It is
	// nil on every other link. See legacy.go.
	Legacy Source
	// DialTimeout bounds connecting and the handshake. Zero is 10 seconds.
	DialTimeout time.Duration
}

// TLSConfig returns the configuration for one new connection to serverName.
// It holds the certificate and trust of this moment: build it again for the
// next connection, as DialTLS and Transport do.
func (c Client) TLSConfig(serverName string) (*tls.Config, error) {
	current, err := load(c.Source)
	if err != nil {
		return nil, err
	}
	config := &tls.Config{
		MinVersion:       tls.VersionTLS13,
		ServerName:       serverName,
		RootCAs:          current.pool,
		Certificates:     []tls.Certificate{current.cert},
		VerifyConnection: c.Expect.check,
	}
	if c.Legacy != nil {
		if err := c.acceptLegacy(config, current); err != nil {
			return nil, err
		}
	}
	return config, nil
}

// Transport returns an HTTP transport that uses the current certificate for
// every new connection. The caller may change its limits before the first use.
func (c Client) Transport() *http.Transport {
	return dialingTransport(func(ctx context.Context, network, address string) (net.Conn, error) {
		return c.dial(ctx, network, address, "h2", "http/1.1")
	})
}

func dialingTransport(dial func(ctx context.Context, network, address string) (net.Conn, error)) *http.Transport {
	return &http.Transport{
		DialTLSContext: dial,
		// A transport with its own dialer speaks HTTP/2 only when told to.
		ForceAttemptHTTP2:     true,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
}

// DialTLS opens a connection for HTTP/1.1, which WebSockets need, or for any
// other protocol without negotiation.
func (c Client) DialTLS(ctx context.Context, network, address string) (net.Conn, error) {
	return c.dial(ctx, network, address, "http/1.1")
}

func (c Client) dial(ctx context.Context, network, address string, protocols ...string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", address, err)
	}
	config, err := c.TLSConfig(host)
	if err != nil {
		return nil, err
	}
	config.NextProtos = protocols
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: cmp.Or(c.DialTimeout, 10*time.Second), KeepAlive: 30 * time.Second}, Config: config}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", address, err)
	}
	return conn, nil
}
