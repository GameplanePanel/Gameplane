package main

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// newHealthServer builds the listener of the kubelet's probes, the only plain
// one of the API. It answers a status and nothing else (contracts/ports.md of
// spec 057): fixed paths, GET only, no detail in the answer and nothing of the
// request in the log. No other handler may be added to it.
func newHealthServer(addr string, store *db.Store) *http.Server {
	r := chi.NewRouter()
	empty := func(status int) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
	}
	r.NotFound(empty(http.StatusNotFound))
	r.MethodNotAllowed(empty(http.StatusMethodNotAllowed))
	mountHealthRoutes(r, store)
	return &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       5 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
}

// mountHealthRoutes separates process liveness from database availability.
// Only one readiness ping can wait for a connection at a time, particularly
// important for SQLite's single-connection pool. Concurrent probes fail closed
// immediately instead of queueing more database work. No background work or
// cached success can outlive the two-second request budget.
func mountHealthRoutes(r chi.Router, store *db.Store) {
	r.Get("/healthz", liveness)
	pingSlot := make(chan struct{}, 1)
	var failing atomic.Bool
	notOK := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte("not ok"))
	}
	ready := func(w http.ResponseWriter, req *http.Request) {
		// Kubelet probes reach the API directly and never carry proxy headers;
		// every ingress or proxy hop adds one. Refuse proxied requests so
		// public traffic cannot take the readiness slot.
		if req.Header.Get("X-Forwarded-For") != "" || req.Header.Get("Forwarded") != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		select {
		case pingSlot <- struct{}{}:
			defer func() { <-pingSlot }()
		default:
			notOK(w)
			return
		}
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
		defer cancel()
		if err := store.DB.PingContext(ctx); err != nil {
			// Once per outage. The driver's error can hold parts of the
			// connection string, so it stays out of the log.
			if !failing.Swap(true) {
				slog.Warn("not ready: the database does not answer")
			}
			notOK(w)
			return
		}
		if failing.Swap(false) {
			slog.Info("ready again: the database answers")
		}
		_, _ = w.Write([]byte("ok"))
	}
	r.Get("/readyz", ready)
	// Used to stage a PostgreSQL single writer before enabling rolling
	// replicas. Older API images cannot pass this capability probe.
	if store.Driver == "postgres" {
		r.Get("/readyz/postgres-ha", ready)
	}
}

// liveness says that the process answers. The main listener serves it too, for
// monitoring that asks the panel's public address.
func liveness(w http.ResponseWriter, _ *http.Request) {
	_, _ = w.Write([]byte("ok"))
}
