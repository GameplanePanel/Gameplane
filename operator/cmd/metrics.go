package main

import (
	"crypto/tls"

	"github.com/prometheus/client_golang/prometheus"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/metrics"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/GameplanePanel/gameplane/pki"
)

var refusedCallers = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "gameplane_tls_refused_callers_total",
	Help: "Callers turned away because of their certificate, by reason.",
}, []string{"reason"})

func init() { metrics.Registry.MustRegister(refusedCallers) }

// callerRefused logs and counts a refused caller. Only the name in its
// certificate is logged.
func callerRefused(refused *pki.RefusedError) {
	ctrl.Log.WithName("metrics").Info("caller refused", "caller", refused.Caller, "reason", string(refused.Reason))
	refusedCallers.WithLabelValues(string(refused.Reason)).Inc()
}

// metricsOptions serves the metrics over mTLS, for the certificate of the
// monitoring add-on only (spec 057). On a new install the operator starts
// before its certificate exists; scrapes fail until the issuer has made it.
func metricsOptions(addr string, source pki.Source) metricsserver.Options {
	server := pki.Server{Source: source, Allowed: []pki.Role{pki.RoleMonitoring}, OnRefused: callerRefused}
	return metricsserver.Options{
		BindAddress:   addr,
		SecureServing: true,
		TLSOpts:       []func(*tls.Config){server.Configure},
	}
}
