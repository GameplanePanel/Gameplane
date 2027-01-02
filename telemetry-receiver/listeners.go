package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/GameplanePanel/gameplane/pki"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// The addresses of a receiver that runs beside a panel (PKI_DIR is set).
const (
	defaultPartListen          = ":8443"
	defaultPartDashboardListen = ":8444"
	defaultHealthListen        = ":8081"
	defaultMetricsListen       = ":9090"
)

// listener is one address the receiver serves.
type listener struct {
	name string
	*http.Server
}

func (l listener) serve(ctx context.Context) error {
	slog.Info("telemetry-receiver listening", "listener", l.name, "addr", l.Addr, "tls", l.TLSConfig != nil, "version", Version)
	run := l.ListenAndServe
	if l.TLSConfig != nil {
		run = func() error { return pki.ListenAndServeTLS(ctx, l.Server) }
	}
	return fmt.Errorf("%s listen on %s: %w", l.name, l.Addr, run())
}

// listeners returns what the receiver serves. A provider's receiver, without
// PKI_DIR, stands behind the provider's own TLS proxy. One that runs beside a
// panel holds a certificate of the install instead (spec 057).
func (s *server) listeners() ([]listener, error) {
	if s.cfg.pkiDir != "" {
		return s.partListeners(pki.DirSource(s.cfg.pkiDir))
	}
	out := []listener{{"public", newHTTPServer(s.cfg.listen, s.routes())}}
	// The dashboard listener only exists when a token is configured, so an
	// unconfigured receiver never exposes it.
	if s.cfg.dashboardToken != "" {
		out = append(out, listener{"dashboard", newHTTPServer(s.cfg.dashboardListen, s.dashboardRoutes())})
	}
	return out, nil
}

// partListeners serves reports to the panel's API only, checked in the
// handshake, and what people open in a browser over HTTPS on a port of its
// own. Metrics go to the monitoring certificate, on their port alone. The
// kubelet's port says that the process answers and nothing else.
func (s *server) partListeners(source pki.Source) ([]listener, error) {
	callers, err := pki.Server{Source: source, Allowed: []pki.Role{pki.RoleAPI}, OnRefused: s.callerRefused}.TLSConfig()
	if err != nil {
		return nil, fmt.Errorf("load the certificate from %s: %w", s.cfg.pkiDir, err)
	}
	ingest := newHTTPServer(s.cfg.listen, s.routes())
	ingest.TLSConfig = callers
	scrapers, err := pki.Server{Source: source, Allowed: []pki.Role{pki.RoleMonitoring}, OnRefused: s.callerRefused}.TLSConfig()
	if err != nil {
		return nil, fmt.Errorf("load the certificate from %s: %w", s.cfg.pkiDir, err)
	}
	monitored := http.NewServeMux()
	monitored.Handle("GET /metrics", promhttp.HandlerFor(s.reg, promhttp.HandlerOpts{}))
	metrics := newHTTPServer(s.cfg.metricsListen, monitored)
	metrics.TLSConfig = scrapers
	out := []listener{{"ingest", ingest}, {"metrics", metrics}, {"health", newHTTPServer(s.cfg.healthListen, healthRoutes())}}

	if s.cfg.dashboardToken == "" && !s.cfg.publicSummary {
		return out, nil
	}
	mux := http.NewServeMux()
	if s.cfg.dashboardToken != "" {
		mux.Handle("/", s.dashboardRoutes())
		mux.HandleFunc("/metrics", http.NotFound)
	}
	// Its callers have no certificate of this install, so they cannot use the
	// ingest port.
	if s.cfg.publicSummary {
		mux.HandleFunc("GET /v1/summary", s.summary)
	}
	browser, err := pki.BrowserTLSConfig(source)
	if err != nil {
		return nil, fmt.Errorf("load the certificate from %s: %w", s.cfg.pkiDir, err)
	}
	dashboard := newHTTPServer(s.cfg.dashboardListen, mux)
	dashboard.TLSConfig = browser
	return append(out, listener{"dashboard", dashboard}), nil
}

// callerRefused logs and counts a caller turned away in the handshake. Only
// the name in its certificate is logged.
func (s *server) callerRefused(refused *pki.RefusedError) {
	slog.Warn("caller refused", "caller", refused.Caller, "reason", string(refused.Reason))
	s.refusedCallers.WithLabelValues(string(refused.Reason)).Inc()
}

func newRefusedCallers() *prometheus.CounterVec {
	return prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "gameplane_tls_refused_callers_total",
		Help: "Callers turned away because of their certificate, by reason.",
	}, []string{"reason"})
}

// healthRoutes answers the kubelet: fixed paths, GET only, no detail.
func healthRoutes() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != "/healthz" && r.URL.Path != "/readyz":
			w.WriteHeader(http.StatusNotFound)
		case r.Method != http.MethodGet:
			w.WriteHeader(http.StatusMethodNotAllowed)
		default:
			_, _ = w.Write([]byte("ok"))
		}
	})
}

// validateListeners refuses two listeners on one address.
func (c config) validateListeners() error {
	if c.pkiDir == "" {
		return nil
	}
	seen := map[string]bool{}
	for _, addr := range []string{c.listen, c.healthListen, c.dashboardListen, c.metricsListen} {
		if seen[addr] {
			return errors.New("LISTEN_ADDR, HEALTH_ADDR, METRICS_ADDR and DASHBOARD_LISTEN_ADDR must differ")
		}
		seen[addr] = true
	}
	return nil
}

// shutdownTimeout is how long open requests get to finish.
const shutdownTimeout = 5 * time.Second
