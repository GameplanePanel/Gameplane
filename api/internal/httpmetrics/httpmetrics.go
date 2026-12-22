// Package httpmetrics instruments the API's HTTP router for Prometheus. The
// series go to the default registry, which the separate metrics listener
// serves.
package httpmetrics

import (
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	// unmatched labels requests no route answered.
	unmatched = "unmatched"
	// otherMethod labels methods outside the standard set.
	otherMethod = "other"
)

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gameplane_api_http_requests_total",
		Help: "HTTP requests by method, route pattern and status code. Streams are counted when they end.",
	}, []string{"method", "route", "code"})

	duration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "gameplane_api_http_request_duration_seconds",
		Help:    "Duration of HTTP requests by method and route pattern. Long-lived streams are excluded.",
		Buckets: []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60},
	}, []string{"method", "route"})

	inFlight = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "gameplane_api_http_requests_in_flight",
		Help: "HTTP requests being served, long-lived streams excluded.",
	})

	openStreams = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "gameplane_api_open_streams",
		Help: "Long-lived streams (WebSocket, SSE, large transfers) being served.",
	})
)

// Register adds the database pool statistics and the build info to the default
// registry. A repeated call keeps what the first one registered.
func Register(db *sql.DB, version string) {
	register(prometheus.DefaultRegisterer, db, version)
}

func register(reg prometheus.Registerer, db *sql.DB, version string) {
	info := prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "gameplane_api_build_info",
		Help:        "API build information; always 1.",
		ConstLabels: prometheus.Labels{"version": version},
	})
	info.Set(1)
	for _, c := range []prometheus.Collector{collectors.NewDBStatsCollector(db, "gameplane"), info} {
		var already prometheus.AlreadyRegisteredError
		if err := reg.Register(c); err != nil && !errors.As(err, &already) {
			slog.Warn("register API metrics", "err", err)
		}
	}
}

// Middleware counts and times every request. Mount it before all other
// middleware, so that it sees the status of recovered panics and refusals.
// isStream reports the long-lived requests, which are left out of the duration
// histogram and the in-flight gauge and counted as open streams instead.
func Middleware(isStream func(*http.Request) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			stream := isStream(req)
			gauge := inFlight
			if stream {
				gauge = openStreams
			}
			gauge.Inc()
			start := time.Now()
			// The wrapper keeps Flush, Hijack and Unwrap.
			ww := middleware.NewWrapResponseWriter(w, req.ProtoMajor)
			returned := false
			// Deferred so a panic (http.ErrAbortHandler passes through the
			// recoverer) neither leaks a gauge nor goes uncounted.
			defer func() {
				gauge.Dec()
				status := ww.Status()
				if status == 0 {
					status = http.StatusOK
					if !returned {
						status = http.StatusInternalServerError
					}
				}
				method := methodLabel(req.Method)
				route := routeLabel(req, status)
				requests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
				if !stream {
					duration.WithLabelValues(method, route).Observe(time.Since(start).Seconds())
				}
			}()
			next.ServeHTTP(ww, req)
			returned = true
		})
	}
}

func methodLabel(method string) string {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace:
		return method
	default:
		return otherMethod
	}
}

// routeLabel returns the chi route pattern that served req, never any part of
// the requested path. A request refused before routing has no pattern and is
// unmatched. So is one that no route accepts: it ends in 404 or 405, or keeps
// the trailing "/*" of the subrouter that did not route it. A handler
// registered on a wildcard keeps its pattern.
func routeLabel(req *http.Request, status int) string {
	rctx := chi.RouteContext(req.Context())
	if rctx == nil {
		return unmatched
	}
	pattern := rctx.RoutePattern()
	if pattern == "" {
		return unmatched
	}
	suspect := status == http.StatusNotFound || status == http.StatusMethodNotAllowed || strings.HasSuffix(pattern, "/*")
	if suspect && rctx.Routes != nil {
		path := req.URL.RawPath
		if path == "" {
			path = req.URL.Path
		}
		if !rctx.Routes.Match(chi.NewRouteContext(), req.Method, path) {
			return unmatched
		}
	}
	return pattern
}
