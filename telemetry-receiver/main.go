// Command telemetry-receiver is the collection endpoint for Gameplane's
// anonymous usage telemetry. The API's reporter (api/internal/telemetry)
// POSTs a tiny JSON payload — {version, servers, templates}, nothing
// identifying — once a day when the admin has opted in; this receiver
// validates it, logs it structurally, and exposes aggregate Prometheus
// metrics so an operator can chart adoption without storing raw reports.
//
// It is deliberately standalone (own module, stdlib + client_golang +
// modernc.org/sqlite, no cgo) so it can run anywhere: in-cluster via the
// gameplane-telemetry-receiver add-on chart, or on a public host
// collecting reports from many installs. Aggregates live in a SQLite file
// under DATA_DIR (see store.go); raw reports are never stored.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/telemetryschema"
	"github.com/prometheus/client_golang/prometheus"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "dev"

// maxBody bounds the inbound POST body. Real payloads are well under a
// kilobyte; this just stops a misdirected client from streaming at us.
const maxBody = 16 << 10

// HTTP server timeouts: the whole-body read is bounded so a client can't
// hold /ingest open after sending a report.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 15 * time.Second
	idleTimeout       = 120 * time.Second
	// maxHeaderBytes bounds the request headers on both listeners. The
	// largest legitimate headers (signature, proof-of-work, session cookie)
	// are a few hundred bytes; net/http's 1 MiB default lets each
	// connection make the receiver buffer far more than any report needs.
	maxHeaderBytes = 16 << 10
)

// Route label values of gameplane_telemetry_rate_limited_total.
const (
	routeIngest  = "ingest"
	routeLogin   = "login"
	routeSummary = "summary"
)

// maxVersionLabels bounds how many different valid version labels hold a
// label at a time (versionlabel.go); telemetryschema.VersionRE limits each
// label's syntax.
const maxVersionLabels = 128

// Configuration defaults and the enforced minimums for the two retention
// settings (spec 022 OD-3, OD-4).
const (
	defaultDashboardListen        = ":8081"
	defaultIngestSourceDailyLimit = 20
	// defaultIngestSourcePerMinute is the per-source request budget of
	// /ingest, counting every request, refused ones included.
	defaultIngestSourcePerMinute = 60
	defaultRetentionDays         = 730
	defaultActivityExpiryDays    = 90
	minRetentionDays             = 365
	minActivityExpiryDays        = 31
	// minDashboardTokenLen is the shortest DASHBOARD_TOKEN run accepts
	// (spec 022 FR-041, research R8).
	minDashboardTokenLen = 32
)

// config holds the receiver's settings. The zero value is valid and means
// "no per-source limits, in-memory store, no dashboard"; loadConfig applies
// the production defaults.
type config struct {
	listen    string
	authToken string

	// pkiDir holds the certificate of a receiver that runs beside a panel
	// (listeners.go). Empty on a provider's receiver.
	pkiDir string
	// healthListen is the kubelet's port; used with pkiDir only.
	healthListen string
	// metricsListen serves /metrics to the monitoring certificate; used with
	// pkiDir only.
	metricsListen string

	// dashboardListen is the dashboard listener address; the listener only
	// starts when dashboardToken is set.
	dashboardListen string
	dashboardToken  string
	// dataDir is the SQLite directory. Empty means an in-memory store.
	dataDir       string
	publicSummary bool
	// trustedProxyCIDRs are the peers whose X-Forwarded-For is trusted.
	trustedProxyCIDRs []netip.Prefix
	// ingestSourceDailyLimit is the accepted reports per source per UTC day;
	// 0 means unlimited.
	ingestSourceDailyLimit int
	// ingestSourcePerMinute is the per-source request rate of /ingest,
	// counting every request whatever its outcome; 0 means unlimited.
	ingestSourcePerMinute int
	retentionDays         int
	activityExpiryDays    int
	// idPepper is the HMAC pepper for install IDs; empty means the store
	// generates one and keeps it in meta.
	idPepper string
	// ingestPoW requires proof-of-work on /ingest and serves /v1/challenge
	// (spec 022 R21). powTargetPerMin, powMinBits and powMaxBits are the
	// normal challenge rate and the lowest and highest difficulty.
	ingestPoW       bool
	powTargetPerMin int
	powMinBits      int
	powMaxBits      int
	// claimPoWBits is the proof-of-work difficulty the first report of a new
	// install ID must carry (claim.go); 0 turns the check off.
	claimPoWBits int

	// loadErrs collects environment values that could not be parsed, so that
	// validate can report them as startup errors.
	loadErrs []error
}

// loadConfig reads the environment. It never fails: unparsable values are
// recorded in loadErrs and reported by validate.
func loadConfig() config {
	pkiDir := envOr("PKI_DIR", "")
	listen, dashboardListen := ":8080", defaultDashboardListen
	if pkiDir != "" {
		listen, dashboardListen = defaultPartListen, defaultPartDashboardListen
	}
	cfg := config{
		pkiDir:          pkiDir,
		healthListen:    envOr("HEALTH_ADDR", defaultHealthListen),
		metricsListen:   envOr("METRICS_ADDR", defaultMetricsListen),
		listen:          envOr("LISTEN_ADDR", listen),
		authToken:       envOr("AUTH_TOKEN", ""),
		dashboardListen: envOr("DASHBOARD_LISTEN_ADDR", dashboardListen),
		dashboardToken:  envOr("DASHBOARD_TOKEN", ""),
		dataDir:         envOr("DATA_DIR", ""),
		publicSummary:   strings.EqualFold(strings.TrimSpace(envOr("PUBLIC_SUMMARY", "")), "true"),
		idPepper:        envOr("ID_PEPPER", ""),
		ingestPoW:       strings.EqualFold(strings.TrimSpace(envOr("INGEST_POW", "")), "true"),
	}
	cfg.ingestSourceDailyLimit = cfg.envInt("INGEST_SOURCE_DAILY_LIMIT", defaultIngestSourceDailyLimit)
	cfg.ingestSourcePerMinute = cfg.envInt("INGEST_SOURCE_PER_MINUTE", defaultIngestSourcePerMinute)
	cfg.retentionDays = cfg.envInt("RETENTION_DAYS", defaultRetentionDays)
	cfg.activityExpiryDays = cfg.envInt("ACTIVITY_EXPIRY_DAYS", defaultActivityExpiryDays)
	cfg.powTargetPerMin = cfg.envInt("INGEST_POW_TARGET_PER_MIN", defaultPoWTargetPerMin)
	cfg.powMinBits = cfg.envInt("INGEST_POW_MIN_BITS", defaultPoWMinBits)
	cfg.powMaxBits = cfg.envInt("INGEST_POW_MAX_BITS", defaultPoWMaxBits)
	cfg.claimPoWBits = cfg.envInt("INGEST_CLAIM_POW_BITS", defaultClaimPoWBits)
	for _, raw := range strings.Split(envOr("TRUSTED_PROXY_CIDRS", ""), ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			cfg.loadErrs = append(cfg.loadErrs, fmt.Errorf("TRUSTED_PROXY_CIDRS: %w", err))
			continue
		}
		cfg.trustedProxyCIDRs = append(cfg.trustedProxyCIDRs, p)
	}
	return cfg
}

// envInt reads an integer variable. Unset or blank gives fallback; a value
// that is not an integer records an error and gives fallback.
func (c *config) envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		c.loadErrs = append(c.loadErrs, fmt.Errorf("%s: %w", key, err))
		return fallback
	}
	return n
}

// validate rejects settings the receiver must not start with. The zero
// config is deliberately not validated: tests and newServer use it to mean
// "no limits"; only run validates the configuration read from the
// environment.
func (c config) validate() error {
	errs := append([]error(nil), c.loadErrs...)
	if c.retentionDays < minRetentionDays {
		errs = append(errs, fmt.Errorf("RETENTION_DAYS must be at least %d, got %d", minRetentionDays, c.retentionDays))
	}
	if c.activityExpiryDays < minActivityExpiryDays {
		errs = append(errs, fmt.Errorf("ACTIVITY_EXPIRY_DAYS must be at least %d, got %d", minActivityExpiryDays, c.activityExpiryDays))
	}
	if c.ingestSourceDailyLimit < 0 {
		errs = append(errs, fmt.Errorf("INGEST_SOURCE_DAILY_LIMIT must not be negative, got %d", c.ingestSourceDailyLimit))
	}
	if c.ingestSourcePerMinute < 0 {
		errs = append(errs, fmt.Errorf("INGEST_SOURCE_PER_MINUTE must not be negative, got %d", c.ingestSourcePerMinute))
	}
	if c.powTargetPerMin < 1 {
		errs = append(errs, fmt.Errorf("INGEST_POW_TARGET_PER_MIN must be at least 1, got %d", c.powTargetPerMin))
	}
	if c.powMinBits < 0 {
		errs = append(errs, fmt.Errorf("INGEST_POW_MIN_BITS must not be negative, got %d", c.powMinBits))
	}
	if c.powMaxBits < c.powMinBits || c.powMaxBits > telemetryschema.MaxPoWBits {
		errs = append(errs, fmt.Errorf("INGEST_POW_MAX_BITS must be between INGEST_POW_MIN_BITS (%d) and %d, got %d",
			c.powMinBits, telemetryschema.MaxPoWBits, c.powMaxBits))
	}
	if c.claimPoWBits < 0 || c.claimPoWBits > telemetryschema.MaxPoWBits {
		errs = append(errs, fmt.Errorf("INGEST_CLAIM_POW_BITS must be between 0 and %d, got %d",
			telemetryschema.MaxPoWBits, c.claimPoWBits))
	}
	return errors.Join(errs...)
}

// validateDashboardToken refuses a dashboard credential that is set but
// shorter than minDashboardTokenLen characters (spec 022 FR-041). run calls
// it next to validate; it is separate so that validate, which tests call on
// configs with placeholder tokens, keeps its behavior.
func (c config) validateDashboardToken() error {
	if n := utf8.RuneCountInString(c.dashboardToken); c.dashboardToken != "" && n < minDashboardTokenLen {
		return fmt.Errorf("DASHBOARD_TOKEN must be at least %d characters, got %d (generate one from 32 random bytes)",
			minDashboardTokenLen, n)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

// payload mirrors api/internal/telemetry's report shape.
type payload struct {
	Version   string
	Servers   int
	Templates int
}

// errInvalidPayload is returned by decodePayload for any body that
// telemetryschema.Decode rejects, and for any report that carries the
// extended tier. The ingest handler no longer calls decodePayload: it decodes
// with telemetryschema.Decode directly and accepts ext (T072).
var errInvalidPayload = errors.New("invalid payload")

// decodePayload parses a body that has already been read in full. It is a
// thin wrapper over telemetryschema.Decode, which owns the strict parsing
// rules (exactly one object, exact case-sensitive keys, no duplicates or
// nulls, nothing trailing). Every failure, including an unsupported
// schema, is reported as errInvalidPayload with the cause kept in the
// chain. Reports carrying ext are rejected too: this wrapper keeps the
// basic-only parse that main_test.go covers.
func decodePayload(body []byte) (payload, error) {
	rep, info, err := telemetryschema.Decode(body)
	if err != nil {
		return payload{}, fmt.Errorf("%w: %w", errInvalidPayload, err)
	}
	if rep.Ext != nil || info.ExtDropped {
		return payload{}, fmt.Errorf("%w: extended reports are not accepted", errInvalidPayload)
	}
	return payload{Version: rep.Version, Servers: rep.Servers, Templates: rep.Templates}, nil
}

type server struct {
	cfg   config
	reg   *prometheus.Registry
	store *store

	versionMu sync.Mutex
	versions  versionBook

	// now is the clock for day bucketing and limiter windows; tests replace it.
	now func() time.Time
	// daily is the per-source accepted-reports-per-UTC-day counter (T062).
	daily *dailyLimiter
	// ingestLimiter is the per-source request bucket of /ingest; nil when
	// INGEST_SOURCE_PER_MINUTE is 0.
	ingestLimiter *bucketLimiter
	// summaryLimiter and summaryCache serve GET /v1/summary (T079).
	summaryLimiter *bucketLimiter
	summaries      summaryCache

	reports     *prometheus.CounterVec
	servers     prometheus.Histogram
	templates   prometheus.Histogram
	rateLimited *prometheus.CounterVec
	// duplicates counts same-day repeat extended reports (T072).
	duplicates prometheus.Counter
	// extReports counts extended reports that changed the aggregates (T072).
	extReports prometheus.Counter
	// refused counts reports refused by the signature, window, claim or
	// replay checks, by reason (T083).
	refused *prometheus.CounterVec
	// refusedCallers counts callers turned away in the TLS handshake.
	refusedCallers *prometheus.CounterVec

	// pow, powLimiter and powChallenges are the proof-of-work state (T102).
	// pow and powLimiter are nil unless INGEST_POW is on (initPoW).
	pow           *powState
	powLimiter    *bucketLimiter
	powChallenges prometheus.Counter
	// claims marks sources with a pending new-install claim; nil unless
	// INGEST_CLAIM_POW_BITS is above 0.
	claims *claimMarks
}

// newServer builds a server backed by a private in-memory store, whatever
// cfg.dataDir says. Tests use it; main goes through newServerWithStore.
func newServer(cfg config) *server {
	memCfg := cfg
	memCfg.dataDir = ""
	st, err := openStore(context.Background(), memCfg)
	if err != nil {
		// Opening a private in-memory database only fails if the SQLite
		// driver itself is broken, which is not recoverable.
		panic(fmt.Sprintf("telemetry-receiver: in-memory store: %v", err))
	}
	return newServerWithStore(cfg, st)
}

// newServerWithStore builds a server over a store the caller opened and
// owns.
func newServerWithStore(cfg config, st *store) *server {
	reg := prometheus.NewRegistry()
	s := &server{
		cfg:            cfg,
		reg:            reg,
		store:          st,
		versions:       newVersionBook(),
		now:            time.Now,
		daily:          newDailyLimiter(cfg.ingestSourceDailyLimit),
		summaryLimiter: newBucketLimiter(summaryPerMinute, summaryBurst),
		reports: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gameplane_telemetry_reports_total",
			Help: "Telemetry reports accepted, by reported Gameplane version.",
		}, []string{"version"}),
		// Fleet-size distributions: the buckets skew small because a
		// typical install is a homelab; the top bucket catches big ones.
		servers: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gameplane_telemetry_servers",
			Help:    "Distribution of GameServer counts across reports.",
			Buckets: []float64{0, 1, 2, 5, 10, 25, 50, 100, 250},
		}),
		templates: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "gameplane_telemetry_templates",
			Help:    "Distribution of GameTemplate counts across reports.",
			Buckets: []float64{0, 1, 2, 5, 10, 25, 50, 100, 250},
		}),
		rateLimited: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gameplane_telemetry_rate_limited_total",
			Help: "Requests refused by a per-source limit, by route.",
		}, []string{"route"}),
		duplicates: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gameplane_telemetry_duplicates_total",
			Help: "Extended reports that repeated an install's report of the same UTC day.",
		}),
		extReports: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "gameplane_telemetry_extended_reports_total",
			Help: "Extended reports that were counted in the aggregates.",
		}),
		refused: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gameplane_telemetry_refused_total",
			Help: "Extended reports refused by the signature, window, claim or replay checks, by reason.",
		}, []string{"reason"}),
		refusedCallers: newRefusedCallers(),
	}
	if cfg.ingestSourcePerMinute > 0 {
		s.ingestLimiter = newBucketLimiter(cfg.ingestSourcePerMinute, cfg.ingestSourcePerMinute)
	}
	reg.MustRegister(s.reports, s.servers, s.templates, s.rateLimited, s.duplicates, s.extReports, s.refused, s.refusedCallers)
	s.initPoW()
	for _, reason := range []string{refuseBadSignature, refuseStale, refuseIDClaimed, refuseReplay} {
		s.refused.WithLabelValues(reason)
	}
	// Make the series visible from the start, so a scrape shows 0 rather
	// than nothing.
	s.rateLimited.WithLabelValues(routeIngest)
	s.rateLimited.WithLabelValues(routeLogin)
	s.rateLimited.WithLabelValues(routeSummary)
	return s
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})
	mux.HandleFunc("POST /ingest", s.ingest)
	mux.HandleFunc("GET /v1/summary", s.summary)
	mux.HandleFunc("GET /v1/challenge", s.challenge)
	return mux
}

func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
	}
}

func run(cfg config) error {
	if err := errors.Join(cfg.validate(), cfg.validateDashboardToken(), cfg.validateListeners()); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return serve(ctx, cfg)
}

func serve(ctx context.Context, cfg config) error {
	st, err := openStore(ctx, cfg)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if cerr := st.close(); cerr != nil {
			slog.Error("close store", "err", cerr)
		}
	}()
	s := newServerWithStore(cfg, st)

	// The hourly lifecycle job (retention sweep, day rollover) stops before
	// the store is closed: defers run last-in first.
	lifeCtx, stopLife := context.WithCancel(ctx)
	lifeDone := make(chan struct{})
	go func() {
		defer close(lifeDone)
		st.runLifecycle(lifeCtx, cfg.retentionDays, time.Now)
	}()
	defer func() {
		stopLife()
		<-lifeDone
	}()

	servers, err := s.listeners()
	if err != nil {
		return err
	}
	slog.Info("telemetry-receiver starting", "auth", cfg.authToken != "", "dashboard", cfg.dashboardToken != "")
	errCh := make(chan error, len(servers))
	for _, l := range servers {
		go func() { errCh <- l.serve(ctx) }()
	}
	select {
	case err := <-errCh:
		for _, h := range servers {
			_ = h.Close()
		}
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
		defer cancel()
		var errs []error
		for _, h := range servers {
			errs = append(errs, h.Shutdown(shutdownCtx))
		}
		return errors.Join(errs...)
	}
}

func main() {
	if err := run(loadConfig()); err != nil && !errors.Is(err, http.ErrServerClosed) {
		slog.Error("telemetry-receiver failed", "err", err)
		os.Exit(1)
	}
}
