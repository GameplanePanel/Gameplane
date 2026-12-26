package main

import (
	"fmt"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/GameplanePanel/gameplane/pki"
)

// newMonitoredServer is newMetricsServer over mTLS, for the certificate of the
// monitoring add-on only (spec 057). An agent that still holds a certificate
// of the old agent CA refuses every scrape until the operator has moved it.
func newMonitoredServer(addr string, source pki.Source, refused func(*pki.RefusedError)) (*http.Server, error) {
	config, err := pki.Server{Source: source, Allowed: []pki.Role{pki.RoleMonitoring}, OnRefused: refused}.TLSConfig()
	if err != nil {
		return nil, fmt.Errorf("load the agent's certificate: %w", err)
	}
	server := newMetricsServer(addr)
	server.TLSConfig = config
	return server, nil
}

// newMetricsServer builds the listener that serves Prometheus metrics. It is
// separate from the mTLS control listener (--addr), so the certificate of
// Prometheus opens /metrics and nothing else; every other path answers 404.
// The monitoring add-on's PodMonitor targets this listener's containerPort
// (named "metrics-tls" by the operator; see buildAgentContainer).
func newMetricsServer(addr string) *http.Server {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	return &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}
