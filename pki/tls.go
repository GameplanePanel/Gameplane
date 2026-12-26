package pki

import (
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
}

// TLSConfig returns the configuration of a port that needs a client
// certificate. The caller is checked in the handshake, so a refused one never
// gets to send a request. It fails when there is no usable certificate now.
func (s Server) TLSConfig() (*tls.Config, error) {
	if err := Check(s.Source); err != nil {
		return nil, err
	}
	allowed := slices.Clone(s.Allowed)
	base := serverConfig()
	base.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		current, err := load(s.Source)
		if err != nil {
			return nil, err
		}
		config := serverConfig()
		config.Certificates = []tls.Certificate{current.cert}
		// The callers' authorities are announced so that a caller with two
		// certificates can choose. The certificate itself is verified below
		// and not by crypto/tls, which gives no way to count a refusal.
		config.ClientCAs = current.pool
		config.ClientAuth = tls.RequestClientCert
		config.VerifyConnection = func(state tls.ConnectionState) error {
			refused := admit(state.PeerCertificates, current.pool, allowed)
			if refused == nil {
				return nil
			}
			if s.OnRefused != nil {
				s.OnRefused(refused)
			}
			return refused
		}
		return config, nil
	}
	return base, nil
}

// BrowserTLSConfig returns the configuration of a port people reach through
// an Ingress controller: HTTPS without a client certificate (OD-3).
func BrowserTLSConfig(src Source) (*tls.Config, error) {
	if err := Check(src); err != nil {
		return nil, err
	}
	config := serverConfig()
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
}

// TLSConfig returns the configuration for one new connection to serverName.
// It holds the certificate and trust of this moment: build it again for the
// next connection, as DialTLS and Transport do.
func (c Client) TLSConfig(serverName string) (*tls.Config, error) {
	current, err := load(c.Source)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:       tls.VersionTLS13,
		ServerName:       serverName,
		RootCAs:          current.pool,
		Certificates:     []tls.Certificate{current.cert},
		VerifyConnection: c.Expect.check,
	}, nil
}

// Transport returns an HTTP transport that uses the current certificate for
// every new connection. The caller may change its limits before the first use.
func (c Client) Transport() *http.Transport {
	return &http.Transport{
		DialTLSContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return c.dial(ctx, network, address, "h2", "http/1.1")
		},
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
	dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}, Config: config}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", address, err)
	}
	return conn, nil
}
