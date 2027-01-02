// Package auth checks who calls the agent.
//
// The agent listens with mTLS only. Its certificate names it as the agent of
// one server and comes from the install CA, and so does every caller's: the
// handshake lets in the roles given to ServerTLS, and Only narrows them per
// group of routes. In the transition release an agent may still hold a
// certificate of the old agent CA, which names nobody; it then accepts every
// certificate of that CA on every route, as before.
package auth

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/GameplanePanel/gameplane/pki"
)

// Config holds the configuration for setting up the authenticator.
type Config struct {
	ClientCAFile string // authorities of the callers
}

// Authenticator checks callers and counts the ones it refuses.
type Authenticator struct {
	refused *prometheus.CounterVec
}

// New creates a new Authenticator from the supplied configuration.
func New(cfg Config) (*Authenticator, error) {
	if cfg.ClientCAFile == "" {
		return nil, errors.New("no auth configured: provide --tls-client-ca")
	}
	return &Authenticator{refused: prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "gameplane_tls_refused_callers_total",
		Help: "Callers turned away because of their certificate, by reason.",
	}, []string{"reason"})}, nil
}

// Collector returns the count of refused callers.
func (a *Authenticator) Collector() prometheus.Collector { return a.refused }

// Refused logs and counts a refused caller. Only the name in its certificate
// is logged.
func (a *Authenticator) Refused(refused *pki.RefusedError) {
	LogRefused(refused)
	a.refused.WithLabelValues(string(refused.Reason)).Inc()
}

// LogRefused logs a refused caller, for a listener without metrics.
func LogRefused(refused *pki.RefusedError) {
	slog.Warn("caller refused", "caller", refused.Caller, "reason", string(refused.Reason))
}

// Middleware returns an HTTP middleware that lets in requests whose client
// certificate was verified in the handshake.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return a.check(next, nil)
}

// Only is Middleware for one group of routes: a caller with an identity also
// needs one of the given roles.
func (a *Authenticator) Only(allowed ...pki.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return a.check(next, allowed)
	}
}

func (a *Authenticator) check(next http.Handler, allowed []pki.Role) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		caller, err := pki.Caller(req.TLS)
		switch {
		case err != nil && (req.TLS == nil || len(req.TLS.VerifiedChains) == 0):
			http.Error(w, "client certificate required", http.StatusUnauthorized)
			return
		case err != nil:
			// A certificate without an identity gets past the handshake only
			// while the agent is still served by the old agent CA.
		case allowed != nil && !slices.Contains(allowed, caller.Role):
			a.Refused(&pki.RefusedError{Reason: pki.RefusedRole, Caller: caller.String()})
			http.Error(w, "caller not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// Allow names the roles a listener lets in, and what to do about the others.
func Allow(onRefused func(*pki.RefusedError), roles ...pki.Role) func(*pki.Server) {
	return func(server *pki.Server) {
		server.OnRefused = onRefused
		server.Allowed = roles
	}
}

// ServerTLS builds a tls.Config enforcing client-cert verification
// against the supplied CA bundle. Once the serving certificate carries an
// identity, callers need one of the roles named with Allow; without Allow
// nobody gets in. Material is validated at startup and loaded
// again for each new handshake so projected Secret renewal needs no rollout.
// It advertises HTTP/2 and HTTP/1.1, matching the agent's HTTP server. Callers
// using other protocol policies must set NextProtos to their supported list.
func ServerTLS(certFile, keyFile, clientCAFile string, options ...func(*pki.Server)) (*tls.Config, error) {
	server := pki.Server{AllowLegacy: true}
	for _, option := range options {
		option(&server)
	}
	paths := []string{certFile, keyFile, clientCAFile}
	cfg, err := againIfMissing(func() (*tls.Config, error) { return loadServerTLS(paths, os.ReadFile) })
	if err != nil {
		return nil, err
	}
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		current, err := againIfMissing(func() (*tls.Config, error) { return loadServerTLS(paths, os.ReadFile) })
		if err != nil {
			// Do not fall back to cached certificates or trust after bad rotation.
			return nil, err
		}
		// Retain caller-provided TLS settings without mutating a configuration
		// already in use by another handshake.
		next := cfg.Clone()
		next.GetConfigForClient = nil
		next.Certificates = current.Certificates
		next.ClientCAs = current.ClientCAs
		next.ClientAuth = tls.RequireAndVerifyClientCert
		next.MinVersion = max(next.MinVersion, tls.VersionTLS12)
		next.SessionTicketsDisabled = true
		server.Guard(next)
		return next, nil
	}
	return cfg, nil
}

// loadServerTLS reads one generation of every projected volume before parsing
// any material. Resolving each visible file separately can mix a serving pair
// from one generation with a client CA from another, even when the key matches.
func loadServerTLS(paths []string, readFile func(string) ([]byte, error)) (*tls.Config, error) {
	pinned := make([]string, len(paths))
	generations := make(map[string]string)
	for i, path := range paths {
		if path == "" {
			continue
		}
		path = filepath.Clean(path)
		dir := filepath.Dir(path)
		generation, ok := generations[dir]
		if !ok {
			target, err := os.Readlink(filepath.Join(dir, "..data"))
			switch {
			case err == nil:
				generation = filepath.Join(dir, target)
			case errors.Is(err, os.ErrNotExist):
				// Regular files remain supported for non-Kubernetes deployments.
				generation = dir
			default:
				return nil, fmt.Errorf("resolve TLS Secret generation: %w", err)
			}
			generations[dir] = generation
		}
		pinned[i] = filepath.Join(generation, filepath.Base(path))
	}
	certPEM, err := readFile(pinned[0])
	if err != nil {
		return nil, fmt.Errorf("server keypair: %w", err)
	}
	keyPEM, err := readFile(pinned[1])
	if err != nil {
		return nil, fmt.Errorf("server keypair: %w", err)
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("server keypair: %w", err)
	}
	pool := x509.NewCertPool()
	if pinned[2] != "" {
		ca, err := readFile(pinned[2])
		if err != nil {
			return nil, fmt.Errorf("read client CA: %w", err)
		}
		// AppendCertsFromPEM silently skips invalid certificates. Validate every
		// certificate block first so a partially corrupt rotation fails closed.
		for rest := ca; len(rest) > 0; {
			var block *pem.Block
			block, rest = pem.Decode(rest)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" {
				continue
			}
			if _, err := x509.ParseCertificate(block.Bytes); err != nil {
				return nil, fmt.Errorf("parse client CA certificate: %w", err)
			}
		}
		if !pool.AppendCertsFromPEM(ca) {
			return nil, errors.New("client CA bundle contains no valid certs")
		}
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS12,
		// net/http adjusts ALPN on its own clone. Set our HTTP protocols
		// explicitly so GetConfigForClient's replacement retains negotiation.
		NextProtos: []string{"h2", "http/1.1"},
		// Every new connection must verify against the current client CA.
		// TLS 1.2/1.3 session resumption would otherwise retain stale trust.
		SessionTicketsDisabled: true,
	}, nil
}
