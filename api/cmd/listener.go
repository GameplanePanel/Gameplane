package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/netguard"
	"github.com/GameplanePanel/gameplane/pki"
)

var refusedCallers = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "gameplane_tls_refused_callers_total",
	Help: "Callers turned away because of their certificate, by reason.",
}, []string{"reason"})

// callerRefused logs and counts a refused caller. Only the name in its
// certificate is logged.
func callerRefused(refused *pki.RefusedError) {
	slog.Warn("caller refused", "caller", refused.Caller, "reason", string(refused.Reason))
	refusedCallers.WithLabelValues(string(refused.Reason)).Inc()
}

// checkCertificate says which file is missing or unusable.
func checkCertificate(pkiDir string) error {
	if pkiDir == "" {
		return errors.New("--pki-dir is not set: name the folder with tls.crt, tls.key and ca.crt")
	}
	if err := pki.Check(pki.DirSource(pkiDir)); err != nil {
		return fmt.Errorf("load the API's certificate from %s: %w", pkiDir, err)
	}
	return nil
}

// newMainServer builds the API's main listener: mTLS, for the web front end
// and the SFTP endpoint of this install only (spec 057). It fails without a
// usable certificate, since there is no plain port to fall back to.
func newMainServer(addr, pkiDir string, handler http.Handler) (*http.Server, error) {
	config, err := pki.Server{
		Source:    pki.DirSource(pkiDir),
		Allowed:   []pki.Role{pki.RoleWeb, pki.RoleSFTP},
		OnRefused: callerRefused,
	}.TLSConfig()
	if err != nil {
		return nil, fmt.Errorf("load the API's certificate from %s: %w", pkiDir, err)
	}
	server := newAPIServer(addr, handler)
	server.TLSConfig = config
	return server, nil
}

func newAPIServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		// No ReadTimeout: it would cut large uploads and, once it expired, cancel
		// long downloads and streams. bodyReadDeadline bounds request bodies instead.
		// IdleTimeout closes keep-alive connections that send no further request.
		IdleTimeout: 2 * time.Minute,
		// 64 KiB header ceiling blocks request-smuggling probes and
		// cheap header-flood DoS. Legitimate clients never need more.
		MaxHeaderBytes: 64 << 10,
	}
}

// clientIP records who sent a request. Forwarded headers count only when the
// web front end passes the request on, or on the Ingress port, and then only
// from the trusted proxy networks: any other part names itself.
func clientIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		proxied := auth.ClientIPFromTrustedProxies(trusted)(next)
		direct := auth.ClientIPFromTrustedProxies(nil)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			caller, err := pki.Caller(req.TLS)
			if err == nil && caller.Role == pki.RoleWeb || onIngressPort(req.Context()) {
				proxied.ServeHTTP(w, req)
				return
			}
			direct.ServeHTTP(w, req)
		})
	}
}

// ingressPort marks the requests that came in on the Ingress port.
type ingressPort struct{}

func onIngressPort(ctx context.Context) bool {
	return ctx.Value(ingressPort{}) != nil
}

// sftpRoutes is where the SFTP endpoint signs users in and lists servers. It
// calls the main port with its own certificate, a browser never does.
const sftpRoutes = "/sftp/"

// hideFromIngress answers 404 on the Ingress port for the routes that no
// browser uses. It must run after canonicalRoutePath, on the routed path.
func hideFromIngress(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if onIngressPort(req.Context()) && strings.HasPrefix(req.URL.Path, sftpRoutes) {
			http.NotFound(w, req)
			return
		}
		next.ServeHTTP(w, req)
	})
}

// newIngressServer builds the listener for an install without the web front
// end, whose Ingress controller calls the API directly: HTTPS with the API's
// certificate, without a client certificate (OD-3 of spec 057). It serves the
// routes a browser uses (hideFromIngress). The health and metrics listeners are
// not reachable through it.
func newIngressServer(addr, pkiDir string, handler http.Handler) (*http.Server, error) {
	config, err := pki.BrowserTLSConfig(pki.DirSource(pkiDir))
	if err != nil {
		return nil, fmt.Errorf("load the API's certificate from %s: %w", pkiDir, err)
	}
	server := newAPIServer(addr, handler)
	server.TLSConfig = config
	server.BaseContext = func(net.Listener) context.Context {
		return context.WithValue(context.Background(), ingressPort{}, true)
	}
	return server, nil
}

// checkPorts refuses two listeners on one address: the second would fail to
// start, or its handler would end up where nobody expects it.
func checkPorts(flags map[string]string) error {
	seen := map[string]string{}
	for name, addr := range flags {
		if addr == "" {
			continue
		}
		if other, taken := seen[addr]; taken {
			return fmt.Errorf("--%s and --%s must differ: both are %s", min(name, other), max(name, other), addr)
		}
		seen[addr] = name
	}
	return nil
}

// partTransport calls one part of this install over mTLS with the API's own
// certificate, and refuses every plain http address, redirects included.
func partTransport(pkiDir string, role pki.Role) http.RoundTripper {
	return netguard.HTTPSOnly(pki.Client{Source: pki.DirSource(pkiDir), Expect: pki.Expect{Role: role}}.Transport())
}
