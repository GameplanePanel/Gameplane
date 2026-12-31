package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/handlers"
	"github.com/GameplanePanel/gameplane/api/internal/httpmetrics"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/steam"
	"github.com/GameplanePanel/gameplane/api/internal/telemetry"
	"github.com/GameplanePanel/gameplane/api/internal/themes"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/GameplanePanel/gameplane/pki"
)

var Version = "dev"

// parseTrustedProxyPrefix parses a CIDR string and normalizes IPv4-mapped IPv6
// prefixes. If a prefix is IPv4-mapped (e.g., ::ffff:10.0.0.0/112):
// - If Bits() < 96: returns an error (IPv4-mapped prefix too short to contain full IPv4)
// - If Bits() >= 96: returns the unmapped IPv4 prefix (e.g., 10.0.0.0/16 for ::ffff:10.0.0.0/112)
// Plain IPv4 and IPv6 prefixes are returned unchanged.
func parseTrustedProxyPrefix(cidr string) (netip.Prefix, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil {
		return netip.Prefix{}, err
	}

	if prefix.Addr().Is4In6() {
		if prefix.Bits() < 96 {
			return netip.Prefix{}, fmt.Errorf("IPv4-mapped prefix %q has less than 96 bits; unmapped IPv4 range would be incomplete", cidr)
		}
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96), nil
	}

	return prefix, nil
}

func main() {
	// Level from the environment first so the subcommand dispatch and
	// bootstrap-admin honor it; the serve path rebuilds the logger from
	// the --log-level flag once it has parsed its flags.
	logger := newLogger(envOr("GAMEPLANE_LOG_LEVEL", "info"))
	slog.SetDefault(logger)
	applyMemoryLimit(logger)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// Subcommand dispatch. The legacy entrypoint (no arg / leading flag)
	// remains the serve path so existing manifests don't break.
	args := os.Args[1:]
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		switch args[0] {
		case "serve":
			args = args[1:]
		case "access-reset":
			if err := runAccessReset(ctx, args[1:], os.Stdin, os.Stdout); err != nil {
				logger.Error("access-reset", "err", err)
				os.Exit(1)
			}
			return
		case "gateway":
			if err := runGateway(ctx, args[1:]); err != nil {
				logger.Error("gateway", "err", err)
				os.Exit(1)
			}
			return
		case "pki":
			if err := runPKI(ctx, args[1:]); err != nil {
				if errors.Is(err, flag.ErrHelp) {
					return
				}
				logger.Error("pki", "err", err)
				os.Exit(1)
			}
			return
		case "bootstrap-admin":
			if err := bootstrapAdmin(ctx, args[1:], os.Stdin, os.Stderr); err != nil {
				logger.Error("bootstrap-admin", "err", err)
				os.Exit(1)
			}
			return
		case "rotate-panel-key":
			if err := rotatePanelKey(ctx, args[1:]); err != nil {
				if errors.Is(err, flag.ErrHelp) {
					return
				}
				logger.Error("rotate-panel-key", "err", err)
				os.Exit(1)
			}
			logger.Info("panel key rotation completed; restart the API with the new key file")
			return
		default:
			logger.Error("unknown subcommand", "name", args[0])
			os.Exit(2)
		}
	}

	var cfg config
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	cfg.bindFlags(fs)
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	// Split the parsed --trusted-proxies value (flag or env default) before
	// the CIDR validation below reads cfg.trustedProxies.
	cfg.resolveTrustedProxies()
	logger = newLogger(cfg.logLevel)
	slog.SetDefault(logger)
	if err := cfg.validatePostgresHA(); err != nil {
		logger.Error("invalid active-active deployment", "err", err)
		os.Exit(2)
	}

	// Before the database is opened: without a certificate nobody could call.
	if err := checkCertificate(cfg.pkiDir); err != nil {
		logger.Error("the API cannot start without its certificate", "err", err)
		os.Exit(1)
	}

	// Validate OIDC configuration flags.
	if err := validateOIDCDefaultRole(cfg.oidcDefaultRole); err != nil {
		logger.Error(err.Error())
		os.Exit(1)
	}

	// Validate and parse OIDC role mapping lists.
	var err error
	cfg.oidcRoleMappingAdminParsed, err = parseRoleMapping(cfg.oidcRoleMappingAdmin)
	if err != nil {
		msg := fmt.Sprintf("invalid --oidc-role-mapping-admin: %v", err)
		logger.Error(msg)
		os.Exit(1)
	}
	cfg.oidcRoleMappingOperatorParsed, err = parseRoleMapping(cfg.oidcRoleMappingOperator)
	if err != nil {
		msg := fmt.Sprintf("invalid --oidc-role-mapping-operator: %v", err)
		logger.Error(msg)
		os.Exit(1)
	}
	cfg.oidcRoleMappingViewerParsed, err = parseRoleMapping(cfg.oidcRoleMappingViewer)
	if err != nil {
		msg := fmt.Sprintf("invalid --oidc-role-mapping-viewer: %v", err)
		logger.Error(msg)
		os.Exit(1)
	}
	// Parse --oidc-role-rules and refuse it next to the old per-role flags (OD-1).
	cfg.oidcRoleRulesParsed, err = parseOIDCRoleRules(cfg.oidcRoleRules)
	if err != nil {
		logger.Error(fmt.Sprintf("invalid --oidc-role-rules: %v", err))
		os.Exit(1)
	}
	if cfg.oidcRoleRules != "" && (cfg.oidcRoleMappingAdmin != "" || cfg.oidcRoleMappingOperator != "" || cfg.oidcRoleMappingViewer != "") {
		logger.Error("--oidc-role-rules cannot be combined with --oidc-role-mapping-admin, --oidc-role-mapping-operator or --oidc-role-mapping-viewer")
		os.Exit(1)
	}

	// Validate and trim trusted proxies CIDR list.
	validProxies := []string{}
	trustedPrefixes := []netip.Prefix{}
	for _, p := range cfg.trustedProxies {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		prefix, perr := parseTrustedProxyPrefix(p)
		if perr != nil {
			logger.Error("invalid trusted proxy CIDR", "cidr", p, "err", perr)
			os.Exit(1)
		}
		validProxies = append(validProxies, p)
		trustedPrefixes = append(trustedPrefixes, prefix)
	}
	cfg.trustedProxies = validProxies

	// Resolve where telemetry goes once, now: a bad default endpoint or an
	// interval below one minute is a configuration error, not something to
	// discover at the first report.
	if cfg.telemetryInterval < time.Minute {
		logger.Error("invalid --telemetry-interval (minimum 1m)", "value", cfg.telemetryInterval.String())
		os.Exit(1)
	}
	// The receiver add-on is not known yet: it is followed once the add-on
	// reader runs (telemetryCurrent below). An endpoint named here is the
	// operator's own and must be https.
	telemetryDest, err := telemetry.ResolveDestination(cfg.telemetryDisabled, cfg.telemetryEndpoint, false)
	if err != nil {
		logger.Error("resolve telemetry destination", "err", err)
		os.Exit(1)
	}
	logger.Info("telemetry destination", "kind", telemetryDest.Kind, "host", telemetryDest.Host)

	// On a new install the API can start before its database accepts
	// connections. Waiting here avoids a crash and restart for that.
	store, err := db.OpenWithStartupWait(ctx, cfg.dbDriver, cfg.dbDSN, dbStartupWait)
	if err != nil {
		logger.Error("open db", "err", err)
		os.Exit(1)
	}
	defer func() { _ = store.Close() }()
	store.AllowNewerSchema = cfg.allowNewerSchema
	if cfg.allowNewerSchema {
		logger.Warn("--allow-newer-schema is set: starting on a database schema newer than this binary; use only for an emergency rollback")
	}
	if err := store.PrepareServing(ctx); err != nil {
		logger.Error("migrate", "err", err)
		os.Exit(1)
	}

	k8s, reg, err := managementClients(ctx, cfg, store)
	if err != nil {
		logger.Error("initialize management storage", "err", err)
		os.Exit(1)
	}

	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	localAuth := auth.NewLocal(store)
	// The Helm-flag OIDC provider (if any) is built once at startup; the
	// registry lists it as the read-only "helm" provider next to the
	// dashboard-managed providers it resolves live from the auth config.
	// Build the Helm-seeded role mapping policy from the parsed CLI flags.
	var helmPolicy *auth.ProviderPolicy
	if cfg.oidcIssuer != "" {
		// Only create RoleMappings if at least one role list is non-empty;
		// nil RoleMappings disables mapping entirely (SC-008 backward compat).
		var roleMappings *auth.RoleMappings
		if len(cfg.oidcRoleMappingAdminParsed) > 0 || len(cfg.oidcRoleMappingOperatorParsed) > 0 || len(cfg.oidcRoleMappingViewerParsed) > 0 {
			roleMappings = &auth.RoleMappings{
				Admin:    cfg.oidcRoleMappingAdminParsed,
				Operator: cfg.oidcRoleMappingOperatorParsed,
				Viewer:   cfg.oidcRoleMappingViewerParsed,
			}
		}
		helmPolicy = &auth.ProviderPolicy{
			GroupsClaim:  cfg.oidcGroupsClaim,
			DefaultRole:  cfg.oidcDefaultRole,
			RoleMappings: roleMappings,
			Rules:        cfg.oidcRoleRulesParsed,
		}
	}
	oidcAuth, err := auth.NewOIDCWithPolicy(ctx, cfg.oidcIssuer, cfg.oidcClientID, cfg.oidcClientSecret, cfg.oidcRedirectURL, helmPolicy)
	if err != nil && cfg.oidcIssuer != "" {
		// An http:// issuer (refused since plain HTTP was removed for URLs
		// that carry credentials) lands here too: the panel keeps running
		// with local sign-in, and the Helm "helm" provider stays absent.
		logger.Error("oidc disabled", "err", err)
	}
	credentialsNS, moduleConfigMapNS := cfg.managementNamespaces()
	if oidcAuth != nil {
		store.HelmOIDCIssuer = cfg.oidcIssuer
	}
	// The security settings ConfigMap of the home cluster lives here (the
	// operator's control-plane namespace). Remote clusters use their own.
	reg.SetControlPlaneNamespace(moduleConfigMapNS)
	authRegistry := auth.NewRegistry(store,
		auth.NewK8sSecretReader(k8s, credentialsNS), oidcAuth, cfg.oidcDisplayName, helmPolicy)
	// Theme marketplace (spec 043): the reserved official source is seeded
	// and reconciled from the chart on every start. Same code path in combined and standalone mode.
	themeSvc := themes.New(themes.Deps{
		Store:         store,
		Logger:        logger,
		LocalRoot:     cfg.themesLocalRoot,
		Kube:          k8s,
		CredentialsNS: credentialsNS,
	})
	if err := themeSvc.SeedOfficial(ctx, cfg.themesOfficial); err != nil {
		logger.Error("seed theme sources", "err", err)
		os.Exit(1)
	}

	// Add-on charts (spec 058) announce themselves with a presence record that
	// the chart mounts into this pod, so no Kubernetes access is needed and a
	// standalone panel sees them too. Installing or removing an add-on takes
	// effect without a restart.
	addons := addon.NewReader(os.Getenv("GAMEPLANE_ADDONS_DIR"), Version, logger)
	// Read once before anything asks: a report due at startup must not go to
	// the project default while the receiver add-on is installed, and no audit
	// event may pass before the bridge add-on is known.
	addons.Refresh()
	go addons.Run(ctx)

	var auditOpts []audit.Option
	var webhookDone <-chan struct{}
	var s3Done <-chan struct{}
	if cfg.auditStdout {
		auditOpts = append(auditOpts, audit.WithStdoutSink(logger))
	}
	startWebhook := func(webhook *audit.WebhookSink) {
		done := make(chan struct{})
		go func() { webhook.Start(ctx); close(done) }()
		webhookDone = done
		auditOpts = append(auditOpts, audit.WithWebhookSink(webhook))
	}
	// The URL named here wins; without one the audit syslog bridge add-on
	// receives the events for as long as it is installed.
	bridge := &bridgeTarget{
		namespace: cfg.namespace, auth: cfg.auditWebhookAuth, tokenFile: bridgeAuthFile, logger: logger,
		status: func() addon.Status { return addons.Get(addon.AuditSyslogBridge) },
	}
	if cfg.auditWebhookURL != "" {
		webhook := audit.NewDurableWebhookSink(cfg.auditWebhookURL, cfg.auditWebhookAuth, store)
		if err := webhook.RequireHTTPS(); err != nil {
			// A plain-http URL: like the S3 sink, the webhook stays off and
			// audit events still land in the database.
			logger.Error("audit webhook sink disabled", "err", err)
		} else {
			startWebhook(webhook)
			logger.Info("audit webhook sink enabled", "url", cfg.auditWebhookURL)
		}
	} else {
		webhook := audit.NewFollowingWebhookSink(bridge.current, store)
		webhook.UseTransport(partTransport(cfg.pkiDir, pki.RoleAuditBridge))
		startWebhook(webhook)
	}
	if cfg.auditS3Endpoint != "" && cfg.auditS3Bucket != "" {
		s3Sink, err := audit.NewDurableS3Sink(audit.S3Config{
			Endpoint:  cfg.auditS3Endpoint,
			Bucket:    cfg.auditS3Bucket,
			Prefix:    cfg.auditS3Prefix,
			Region:    cfg.auditS3Region,
			Insecure:  cfg.auditS3Insecure,
			AccessKey: cfg.auditS3AccessKey,
			SecretKey: cfg.auditS3SecretKey,
		}, store)
		if err != nil {
			// Includes a leftover --audit-s3-insecure (audit.ErrS3PlainHTTP):
			// the sink stays off, audit events still land in the database.
			logger.Error("audit s3 sink disabled", "err", err)
		} else {
			done := make(chan struct{})
			go func() { s3Sink.Start(ctx); close(done) }()
			s3Done = done
			auditOpts = append(auditOpts, audit.WithS3Sink(s3Sink))
			logger.Info("audit s3 sink enabled", "endpoint", cfg.auditS3Endpoint, "bucket", cfg.auditS3Bucket)
		}
	}
	if webhookDone != nil || s3Done != nil {
		auditOpts = append(auditOpts, audit.WithRetentionKeepUndelivered(cfg.auditKeepUndelivered))
	}
	auditor := audit.New(store, auditOpts...)
	handlers.WarnInsecureMemberInvitations()
	// Wire every OIDC provider to the auditor for role-assignment audit events (FR-014):
	// the Helm-flag provider directly, and the dashboard-managed providers through the
	// registry, which attaches the func to each provider it builds.
	// auth must not import audit (audit imports auth), so the dependency is inverted here
	// via a committer that records the decision in the provider's SQL transaction.
	if oidcAuth != nil {
		oidcAuth.AttachRoleDecisionCommitter(auditor.CommitRoleDecision)
		oidcAuth.SetProviderName(auth.HelmProviderName)
	}
	authRegistry.AttachRoleDecisionCommitter(auditor.CommitRoleDecision)
	sessions.AttachMCPAudit(auditor.WriteSync)
	sessions.AttachSFTPAudit(auditor.WriteSync)
	// Reports go to the telemetry receiver add-on while it is installed and
	// no endpoint is set (spec 058): its record names the address.
	telemetryCurrent := telemetry.Follow(telemetryDest, cfg.namespace, func() string {
		status := addons.Get(addon.TelemetryReceiver)
		switch {
		case !status.Installed:
			return ""
		case !status.Usable() || status.Record.Telemetry == nil || status.Record.Telemetry.IngestURL == "":
			// Installed, at an address nobody can tell: reports wait.
			return "unreadable"
		default:
			return status.Record.Telemetry.IngestURL
		}
	})
	// SFTP add-on (spec 040, spec 058): its record names the endpoint's address
	// and Secrets. The name of the host key Secret stays reserved also when it
	// is a name the installer chose, and for an endpoint of another panel.
	sftpRecord := func() (addon.SFTPRecord, bool) {
		if status := addons.Get(addon.SFTP); status.Usable() && status.Record.SFTP != nil {
			return *status.Record.SFTP, true
		}
		return addon.SFTPRecord{}, false
	}
	serveraccess.FollowSFTPHostKeySecret(func() string {
		rec, _ := sftpRecord()
		return rec.HostKeySecret
	})
	// The add-on's Secrets are in the release namespace, which is this pod's own
	// namespace (not the credentials namespace, which may differ).
	releaseNamespace := cmp.Or(os.Getenv("GAMEPLANE_NAMESPACE"), cfg.namespace)
	sftpTokens := &handlers.SFTPTokenFollower{
		Record: sftpRecord, Changed: addons.Subscribe(), Kube: k8s, Namespace: releaseNamespace, Logger: logger,
		Seed: func(ctx context.Context, raw string) error {
			return sessions.SeedSFTPServiceToken(ctx, scope.DefaultCluster, raw)
		},
	}
	go sftpTokens.Run(ctx)

	// Installing add-ons from the panel (spec 058, User Story 6) is on only when
	// the chart runs the installer next to this pod.
	var addonInstaller *handlers.AddonInstaller
	if os.Getenv("GAMEPLANE_ADDON_INSTALLER") == "true" && !cfg.standalone {
		addonInstaller = &handlers.AddonInstaller{Kube: k8s.Typed, Namespace: releaseNamespace, Auditor: auditor, Store: store, Logger: logger}
	}

	// Notification delivery: watch CRD status transitions (server health,
	// backup/restore outcomes) and push matching events to the sinks
	// configured in Admin Settings. Best-effort mirror — never gates
	// reconciliation or requests.
	notifier := notify.New(store, k8s, credentialsNS)

	// Cluster registry: watch Cluster CRDs and populate the client registry
	// with remote cluster connections. Single-cluster installs only have the
	// "local" cluster (the control plane); this watcher loads remote clusters
	// from kubeconfigs stored as Secrets.
	if cfg.remoteClusters {
		go kube.WatchClusters(ctx, k8s, reg, credentialsNS)
	}

	// Optional Steam display-name lookup for player lists. Off unless the
	// key is set; the resolver is then the only holder of the key and of
	// the in-memory cache, and nothing is persisted.
	var playerNames ws.PlayerNameResolver
	if cfg.steamAPIKey != "" {
		playerNames = steam.NewResolver(cfg.steamAPIKey, &steam.Options{
			MaxEntries:  cfg.steamCacheMaxEntries,
			TTL:         cfg.steamCacheTTL,
			NegativeTTL: cfg.steamCacheNegativeTTL,
			Timeout:     cfg.steamTimeout,
		}, nil)
		logger.Info("steam player name lookup enabled")
	} else {
		logger.Info("steam player name lookup disabled; player lists show raw Steam IDs")
	}

	httpmetrics.Register(store.DB, Version)
	r := chi.NewRouter()
	// First, so every later middleware and the router see the unprefixed path.
	r.Use(versionedPath(latestAPIVersion))
	r.Use(httpmetrics.Middleware(isMetricsStream)) // outside Recoverer: panics count as 500
	r.Use(middleware.RequestID, middleware.Recoverer)
	// First, so no later middleware hides the connection's read deadline from it.
	r.Use(bodyReadDeadline(bodyReadTimeout, bodyIdleTimeout))
	if store.Driver == "postgres" {
		shared, err := auth.PostgresRuntime(ctx, store)
		if err != nil {
			logger.Error("initialize shared authentication state", "err", err)
			os.Exit(1)
		}
		r.Use(shared)
	}
	// Client IP middleware runs before rate limiting and audit so the determined
	// IP is used for rate-limit buckets and audit records. X-Forwarded-For is
	// read only when the web front end passes the request on (or on the Ingress
	// port) and the TCP peer is inside the trusted proxy networks, which come
	// from explicit operator configuration (default: private ranges).
	r.Use(clientIP(trustedPrefixes))
	r.Use(secureHeaders)
	r.Use(canonicalRoutePath)
	r.Use(hideFromIngress)
	r.Use(requestTimeout(60 * time.Second))
	r.Use(bodyLimit(1 << 20)) // 1 MiB default; upload proxy raises its own ceiling
	r.Use(audit.Middleware(auditor))
	// Unrouted requests (unknown paths, wrong methods) are not audited. Set
	// before any Mount/Route: chi subrouters inherit these handlers.
	r.NotFound(audit.NotFound)
	r.MethodNotAllowed(audit.MethodNotAllowed)

	// Readiness is on the health listener and metrics are on the metrics
	// listener, both below, never on this public router.
	r.Get("/healthz", liveness)

	serverRuntime := &access.Runtime{Registry: reg, Store: store, OperatorNamespace: moduleConfigMapNS, LocalOnly: !cfg.remoteClusters}
	// Public auth routes
	r.Route("/auth", func(r chi.Router) {
		// Pre-auth: which login methods are enabled, resolved through the
		// registry per request so config saves apply without a restart.
		// Beyond that only the --oidc-auto-redirect setting: no
		// version/host/count — login-privacy.
		r.Get("/providers", handlers.AuthProvidersHandler(authRegistry, cfg.oidcAutoRedirect))
		// Pre-auth: the instance default language for the login page. Only the
		// tag is returned, never more (login privacy); not rate-limited, like
		// /providers.
		r.Get("/locale", handlers.AuthLocaleHandler(store))
		// Rate-limit /login specifically — argon2id is ~200 ms of
		// single-core CPU per attempt, so an unlimited path invites a
		// trivial DoS.
		r.With(auth.LoginLimiter.Middleware).Post("/login", localAuth.HandleLogin(sessions, authRegistry))
		r.With(auth.LoginLimiter.Middleware).Post("/accept-invitation", handlers.AcceptMemberInvitation(serverRuntime, authRegistry))
		r.Post("/logout", sessions.HandleLogout())
		// Dashboard-managed providers, resolved live per request. The
		// callback triggers an IdP token exchange + DB write per hit; cap
		// it so a misbehaving client (or a redirect loop) can't flood
		// either. Unknown/disabled providers 404 neutrally.
		r.Get("/oidc/{provider}/start", handlers.OIDCStart(authRegistry))
		r.With(auth.OIDCCallbackLimiter.Middleware).
			Get("/oidc/{provider}/callback", handlers.OIDCCallback(authRegistry, sessions))
		// Legacy single-provider paths alias the Helm-flag provider — its
		// redirect URL is registered verbatim at existing IdPs. Registered
		// unconditionally; they 404 neutrally when no helm provider exists.
		r.Get("/oidc/start", handlers.OIDCStartLegacy(authRegistry))
		r.With(auth.OIDCCallbackLimiter.Middleware).
			Get("/oidc/callback", handlers.OIDCCallbackLegacy(authRegistry, sessions))
	})

	// Public share link endpoints (unauthenticated, token-guessable)
	// fileAccess decides which servers and file operations a caller may use. The route
	// middleware, the SFTP listing and the rename body check all share it. It is declared
	// before the public routes so the SFTP login routes (spec 040) can use it too.
	fileAccess := rbac.NewFileAccess(reg, reg)
	handlers.MountPublicShares(r, serverRuntime, auth.ShareLimiter)
	// SFTP login (spec 040): service-token routes outside the protected group.
	handlers.MountSFTPLogin(r, sessions, store, fileAccess, auditor)

	// What the telemetry reporter and the admin preview both collect from.
	telemetryDeps := telemetry.Deps{
		AuditFollowed: func() bool { return cfg.auditWebhookURL == "" && bridge.current().URL != "" },
		Kube:          k8s,
		Registry:      reg,
		Store:         store,
		Version:       Version,
		Flags: telemetry.Flags{
			CaptureEnabled:       cfg.captureFeatureEnabled,
			OIDCConfigured:       cfg.oidcIssuer != "",
			AuditWebhook:         cfg.auditWebhookURL != "",
			AuditS3:              cfg.auditS3Endpoint != "" && cfg.auditS3Bucket != "",
			DBDriver:             cfg.dbDriver,
			OfficialModuleSource: cfg.officialModuleSource,
		},
	}

	// The control-plane namespace is outside the game-namespace allow-list.
	// rbac.Middleware and handlers.MountPods read it to gate pod and event reads.
	scope.SetControlPlaneNamespace(cfg.namespace)

	// Internal reads use the same selected cluster and credentials as
	// browser-facing agent routes, including remote-only management installs.
	caller := serverCaller(cfg.pkiDir, cfg.agentClientCert, cfg.agentClientKey, cfg.agentCABundle)
	agentLister := ws.NewClusterAgentClient(reg, credentialsNS, cfg.agentCABundle, cfg.agentClientCert, cfg.agentClientKey).WithCaller(caller)
	// Protected API
	r.Group(func(p chi.Router) {
		p.Use(sessions.Authenticate)
		p.Use(sessions.MCPTokenGuard)
		p.Use(sessions.SFTPSessionGuard)
		// A broad per-IP cap on writes keeps one authenticated client from
		// pegging the DB or k8s API. Reads go through unlimited (the main
		// bottleneck there is the dashboard's own polling).
		p.Use(mutationRateLimit)
		fileAccess.Runtime = serverRuntime
		p.Use(rbac.MiddlewareWithServerAccess(serverRuntime, fileAccess, auditor))
		// Every long stream (WebSocket, SSE, file and log transfers) is re-checked on SQLite and
		// PostgreSQL alike, so logout, expiry, a password reset or a removed permission or server
		// grant closes a console, log or file stream that is already open.
		p.Use(revalidateStreams(sessions, reg, streamRecheckInterval))

		// Precedence: a runtime, admin-configured key (DB row + labelled
		// Secret, resolved lazily per registry.DBKeyFunc) always wins over
		// the startup --curseforge-api-key flag, so adding/rotating a key
		// via /admin/registries/{provider}/secret takes effect without a
		// redeploy. The flag is consulted only when no DB key exists, so
		// air-gapped/GitOps installs that never touch admin config keep
		// working exactly as before.
		regSet := registry.NewSet(Version, registry.FallbackKeys(
			registry.DBKeyFunc(store, registry.NewK8sSecretReader(k8s, credentialsNS)),
			registry.StaticKeys(map[string]string{"curseforge": cfg.curseforgeAPIKey}),
		))
		handlers.MountResourcesWithContent(p, reg, store, auditor, regSet, credentialsNS)
		handlers.MountServerSettingsWithContent(p, reg, auditor, regSet, handlers.RegistryOptions{Home: k8s, ControlNS: credentialsNS})
		handlers.MountFleet(p, reg, store)
		handlers.MountNamespaces(p, reg)
		handlers.MountPodEvents(p, reg)
		handlers.MountPods(p, reg, cfg.namespace)
		handlers.MountLifecycleWithContent(p, reg, auditor, regSet, credentialsNS)
		handlers.MountShareLinks(p, reg, store)
		handlers.MountOwnership(p, reg, store, auditor)
		handlers.MountUsers(p, store, sessions, reg, auditor)
		handlers.MountThemes(p, store, themeSvc)
		handlers.MountInstalledThemes(p, store, themeSvc)
		handlers.MountSFTPServers(p, fileAccess)
		handlers.MountAuditedRoles(p, store, helmPolicy, reg, auditor)
		handlers.MountServerRoles(p, store, auditor)
		handlers.MountServerMembers(p, store, auditor)
		handlers.MountMemberOptions(p, store)
		handlers.MountAccessBlocks(p, store, auditor)
		handlers.MountAccessReview(p, store, auditor, reg, credentialsNS)
		handlers.MountTemplateReview(p, store, auditor)
		handlers.MountAudit(p, auditor)
		telemetrySettings := handlers.TelemetrySettings{Dest: telemetryDest, Current: telemetryCurrent, Interval: cfg.telemetryInterval, Deps: telemetryDeps}
		handlers.MountConfigWithTelemetry(p, store, auditor, oidcAuth != nil, cfg.gameDataStorageClass, helmPolicy, telemetrySettings, credentialsNS)
		handlers.MountTelemetry(p, store, telemetrySettings)
		handlers.MountSecuritySettings(p, reg, auditor)
		handlers.MountDNS(p, reg)
		handlers.MountNotifications(p, notifier, k8s, credentialsNS)
		handlers.MountAuthProviderSecrets(p, k8s, credentialsNS)
		handlers.MountCluster(p, reg, store, Version, cfg.clusterOps, cfg.updateChannel)
		handlers.MountClusterActions(p, k8s, cfg.clusterOps, cfg.clusterExternalAddress)
		// SFTP endpoint per cluster (spec 040, US4): the panel's own address comes from the add-on's record and its
		// host key fingerprint from the host key Secret; remote addresses are stored by PUT /clusters/{name}/sftp.
		sftpMount := handlers.SFTPClusterMount{Sessions: sessions, Kube: k8s, Namespace: releaseNamespace, Record: sftpRecord}
		// GET /users/me/sftp reports the panel's own endpoint (spec 040) only while the SFTP add-on is installed.
		handlers.SetSFTPEndpointSource(handlers.LocalSFTPEndpointSource(sftpMount, reg.DefaultID()))
		if cfg.remoteClusters {
			handlers.MountClustersWithSFTP(p, reg, k8s, credentialsNS, cfg.clusterOps, sftpMount)
		} else {
			handlers.MountClustersWithSFTP(p, reg, nil, credentialsNS, cfg.clusterOps, sftpMount)
		}
		handlers.MountInstallation(p, store, cfg.standalone, Version)
		handlers.MountAddonsWithInstaller(p, addons, Version, releaseNamespace, addonInstaller, func() (map[addon.Name]addon.Run, error) {
			return addon.ReadMigration(addon.DefaultMigrationDir)
		})
		handlers.MountEvents(p, reg)
		handlers.MountDestinations(p, reg)
		handlers.MountTunnelCredentials(p, reg)
		handlers.MountSystemLogs(p, k8s, cfg.namespace)
		handlers.MountModulesWithRegistry(p, reg, moduleConfigMapNS)
		handlers.MountRegistrySecrets(p, k8s, credentialsNS)
		handlers.MountRegistryShareWithOptions(p, k8s, credentialsNS, handlers.RegistryShareOptions{
			StartupKeySet: cfg.curseforgeAPIKey != "",
		})
		handlers.MountRegistryWithOptions(p, reg, regSet, handlers.RegistryOptions{
			Audit:     auditor,
			Home:      k8s,
			ControlNS: credentialsNS,
			Files:     agentLister,
		})
		handlers.MountModUpdatesWithRegistry(p, reg, regSet, agentLister)
		// ID-managed mods (ARK CurseForge ids, Project Zomboid MOD_IDS,
		// Steam Workshop lists): the API only writes GameServer.spec.mods.ids;
		// the operator projects it into the game's env (rule 10).
		handlers.MountModIDsWithRegistry(p, reg)
		captureConfig := handlers.CaptureConfig{
			FeatureEnabled:          cfg.captureFeatureEnabled,
			GatewayNamespace:        credentialsNS,
			Caller:                  caller,
			DefaultRetentionSeconds: cfg.captureDefaultRetentionSecs,
			MaxRetentionSeconds:     cfg.captureMaxRetentionSecs,
			DefaultMaxDurationSecs:  cfg.captureDefaultMaxDurationS,
			DefaultMaxSizeBytes:     cfg.captureDefaultMaxSizeBytes,
		}
		handlers.MountServerCapabilities(p, reg, ws.NewCaptureGatewayClient(reg, credentialsNS), captureConfig)
		handlers.MountCapture(p, reg, auditor, captureConfig, cfg.agentCABundle, cfg.agentClientCert, cfg.agentClientKey)
		handlers.MountBackupArchives(p, reg, auditor, handlers.BackupArchiveConfig{
			GatewayNamespace:     credentialsNS,
			MaxConcurrentExports: cfg.backupsMaxConcurrentExports,
			AgentCABundle:        cfg.agentCABundle,
			AgentClientCert:      cfg.agentClientCert,
			AgentClientKey:       cfg.agentClientKey,
			Caller:               caller,
			MaxUploadBytes:       cfg.backupsMaxUploadBytes,
		})
		ws.MountWithPlayerNames(p, reg, cfg.agentCABundle, cfg.agentClientCert, cfg.agentClientKey, playerNames, ws.AgentGatewayOptions{
			ResolveContent: handlers.ContentResolver(regSet),
			Namespace:      credentialsNS,
			Caller:         caller,
			Files:          fileAccess,
			MaxUploadBytes: cfg.filesMaxUploadBytes,
		})
	})

	// Usage telemetry. Run returns at once when the resolved destination is
	// disabled or none. Otherwise it sends nothing while the admin's basic
	// toggle is off or, on a fresh install, until an admin was shown the
	// notice (spec 022 FR-004); each report slot is claimed in the database.
	reporter := telemetry.New(telemetry.Config{
		Dest:     telemetryDest,
		Current:  telemetryCurrent,
		Interval: cfg.telemetryInterval,
		Auth:     cfg.telemetryAuth,
		Deps:     telemetryDeps,
		Bundled:  partTransport(cfg.pkiDir, pki.RoleTelemetryReceiver),
	})

	// Opt-in audit-event retention. Off by default (0 days = keep forever);
	// when set, a daily sweep prunes events past the window so the table
	// doesn't grow unbounded on long-lived installs.
	workersDone := make(chan struct{})
	go func() {
		defer close(workersDone)
		runPanelWorkers(ctx, store, 2*time.Second, logger, func(leaderCtx context.Context) {
			var jobs sync.WaitGroup
			jobs.Go(func() { sessions.RunGC(leaderCtx, time.Hour) })
			jobs.Go(func() { notify.New(store, k8s, credentialsNS).RunWithRegistry(leaderCtx, reg) })
			jobs.Go(func() { reporter.Run(leaderCtx) })
			jobs.Go(func() { handlers.RunModpackAdoptSweep(leaderCtx, reg, agentLister, logger) })
			// Theme sources refresh on their schedule, on the leader only (spec 043).
			jobs.Go(func() { themeSvc.Run(leaderCtx) })
			if addonInstaller != nil {
				jobs.Go(func() { addonInstaller.RunResults(leaderCtx) })
			}
			jobs.Go(func() {
				auditor.RunRetention(leaderCtx, time.Duration(cfg.auditRetentionDays)*24*time.Hour, 24*time.Hour, logger)
			})
			jobs.Wait()
		})
	}()

	if err := checkPorts(map[string]string{
		"addr": cfg.addr, "health-addr": cfg.healthAddr, "ingress-addr": cfg.ingressAddr, "metrics-addr": cfg.metricsAddr,
	}); err != nil {
		logger.Error("invalid listen addresses", "err", err)
		os.Exit(1)
	}
	srv, err := newMainServer(cfg.addr, cfg.pkiDir, r)
	if err != nil {
		logger.Error("start the API listener", "err", err)
		os.Exit(1)
	}
	listeners := []*http.Server{srv}
	if cfg.ingressAddr != "" {
		ingress, err := newIngressServer(cfg.ingressAddr, cfg.pkiDir, r)
		if err != nil {
			logger.Error("start the Ingress listener", "err", err)
			os.Exit(1)
		}
		listeners = append(listeners, ingress)
	}
	for _, server := range listeners {
		go func() {
			logger.Info("api listening", "addr", server.Addr, "version", Version)
			if err := pki.ListenAndServeTLS(ctx, server); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("listen", "addr", server.Addr, "err", err)
				os.Exit(1)
			}
		}()
	}
	health := newHealthServer(cfg.healthAddr, store)
	go func() {
		if err := health.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("health listen", "err", err)
			os.Exit(1)
		}
	}()

	// Prometheus metrics get their own listener, so the public API port
	// (the one the ingress and the web front end route to) never serves
	// them. It lets in the monitoring certificate only.
	var metricsSrv *http.Server
	if cfg.metricsAddr != "" {
		metricsSrv, err = newMonitoredServer(cfg.metricsAddr, cfg.pkiDir)
		if err != nil {
			logger.Error("start the metrics listener", "err", err)
			os.Exit(1)
		}
		go func() {
			logger.Info("metrics listening", "addr", cfg.metricsAddr)
			if err := metricsSrv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("metrics listen", "err", err)
				os.Exit(1)
			}
		}()
	}

	<-ctx.Done()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutCancel()
	for _, server := range listeners {
		_ = server.Shutdown(shutCtx)
	}
	_ = health.Shutdown(shutCtx)
	if !auditor.WaitLateWrites(shutCtx) {
		logger.Warn("audit events were still waiting to be written at the shutdown deadline")
	}
	select {
	case <-workersDone:
	case <-shutCtx.Done():
		logger.Warn("panel workers did not stop before shutdown deadline")
	}
	if metricsSrv != nil {
		_ = metricsSrv.Shutdown(shutCtx)
	}
	// The webhook worker flushes its buffered audit events once ctx is
	// cancelled; wait for that drain (bounded) so a rolling restart doesn't cut
	// off the final events instead of letting them reach the external sink.
	if webhookDone != nil {
		select {
		case <-webhookDone:
		case <-time.After(3 * time.Second):
			logger.Warn("audit webhook drain did not finish before deadline")
		}
	}
	// The S3 worker makes one last upload pass similarly on ctx cancellation;
	// rows it does not upload go out after the next start.
	if s3Done != nil {
		select {
		case <-s3Done:
		case <-time.After(3 * time.Second):
			logger.Warn("audit s3 drain did not finish before deadline")
		}
	}
}

type config struct {
	remoteClusters      bool
	standalone          bool
	panelKeyFile        string
	panelKeyProvisioned bool
	remoteAllowedCIDRs  string
	addr                string
	healthAddr          string
	ingressAddr         string
	metricsAddr         string
	dbDriver            string
	postgresHA          bool
	dbDSN               string
	logLevel            string

	oidcIssuer                    string
	oidcClientID                  string
	oidcClientSecret              string
	oidcRedirectURL               string
	oidcDisplayName               string
	oidcAutoRedirect              bool
	oidcGroupsClaim               string
	oidcDefaultRole               string
	oidcRoleMappingAdmin          string
	oidcRoleMappingOperator       string
	oidcRoleMappingViewer         string
	oidcRoleMappingAdminParsed    []string
	oidcRoleMappingOperatorParsed []string
	oidcRoleMappingViewerParsed   []string
	oidcRoleRules                 string
	oidcRoleRulesParsed           []auth.RoleRule

	telemetryEndpoint      string
	telemetryAuth          string
	telemetryDisabled      bool
	telemetryInterval      time.Duration
	officialModuleSource   string
	themesOfficial         themes.OfficialConfig
	themesLocalRoot        string
	clusterOps             bool
	clusterExternalAddress string
	updateChannel          string
	curseforgeAPIKey       string
	auditRetentionDays     int
	auditStdout            bool
	auditKeepUndelivered   bool
	auditWebhookURL        string
	auditWebhookAuth       string
	steamAPIKey            string
	steamCacheMaxEntries   int
	steamCacheTTL          time.Duration
	steamCacheNegativeTTL  time.Duration
	steamTimeout           time.Duration
	auditS3Endpoint        string
	auditS3Bucket          string
	auditS3Prefix          string
	auditS3Region          string
	auditS3Insecure        bool
	auditS3AccessKey       string
	auditS3SecretKey       string

	agentCABundle   string
	agentClientCert string
	agentClientKey  string
	pkiDir          string

	captureFeatureEnabled       bool
	captureDefaultRetentionSecs int64
	captureMaxRetentionSecs     int64
	captureDefaultMaxDurationS  int
	captureDefaultMaxSizeBytes  int64
	// filesMaxUploadBytes caps one files/stream upload (Helm files.maxUploadSize).
	filesMaxUploadBytes int64
	// backupsMaxUploadBytes caps one backup-archive upload restore (Helm backups.maxUploadSize).
	backupsMaxUploadBytes int64
	// backupsMaxConcurrentExports caps backup downloads per namespace (Helm backups.maxConcurrentExports).
	backupsMaxConcurrentExports int

	gameDataStorageClass string

	namespace string

	// trustedProxiesRaw is the comma-separated --trusted-proxies value as
	// flag-parsed. trustedProxies is derived from it after fs.Parse in serve.
	trustedProxiesRaw string
	trustedProxies    []string
	// allowNewerSchema lets serve start on a database that a newer API has
	// migrated (--allow-newer-schema). Emergency rollbacks only.
	allowNewerSchema bool
}

// managementNamespaces keeps native module ConfigMaps with API-managed Secrets.
// In standalone mode the first name scopes encrypted records on the panel, while
// --namespace locates module ConfigMaps on the selected remote cluster.
func (c config) managementNamespaces() (credentials, moduleConfigMaps string) {
	credentials = cmp.Or(os.Getenv("GAMEPLANE_CREDENTIALS_NAMESPACE"), c.namespace)
	if c.standalone {
		return credentials, c.namespace
	}
	return credentials, credentials
}

func (c *config) bindFlags(fs *flag.FlagSet) {
	fs.StringVar(&c.addr, "addr", ":8443", "listen address of the main port, mTLS for the web front end and the SFTP endpoint")
	fs.StringVar(&c.healthAddr, "health-addr", ":8081", "listen address of the health port, which answers a status only")
	fs.StringVar(&c.ingressAddr, "ingress-addr", envOr("GAMEPLANE_INGRESS_ADDR", ""), "listen address of the HTTPS port for an Ingress controller that calls the API directly, without the web front end (empty = no such port)")
	fs.StringVar(&c.metricsAddr, "metrics-addr", envOr("GAMEPLANE_METRICS_ADDR", ":9090"),
		"listen address for the Prometheus metrics endpoint, separate from --addr (empty = metrics not served)")
	fs.StringVar(&c.logLevel, "log-level", envOr("GAMEPLANE_LOG_LEVEL", "info"),
		"log verbosity: debug, info, warn, or error")
	fs.StringVar(&c.dbDriver, "db-driver", envOr("GAMEPLANE_DB_DRIVER", "sqlite"), "sqlite or postgres")
	fs.Func("postgres-ha-protocol", "require the named native PostgreSQL active-active protocol", func(v string) error {
		if v != "1" {
			return fmt.Errorf("unsupported PostgreSQL HA protocol %q (supported: 1)", v)
		}
		c.postgresHA = true
		return nil
	})
	secretStringVar(fs, &c.dbDSN, "db-dsn", envOr("GAMEPLANE_DB_DSN", defaultSQLiteDSN), "DSN (default: GAMEPLANE_DB_DSN, or the SQLite file "+defaultSQLiteDSN+")")
	fs.StringVar(&c.oidcIssuer, "oidc-issuer", envOr("GAMEPLANE_OIDC_ISSUER", ""), "OIDC issuer URL (https only; an http:// issuer is refused and OIDC stays disabled)")
	fs.StringVar(&c.oidcClientID, "oidc-client-id", envOr("GAMEPLANE_OIDC_CLIENT_ID", ""), "OIDC client id")
	secretStringVar(fs, &c.oidcClientSecret, "oidc-client-secret", envOr("GAMEPLANE_OIDC_CLIENT_SECRET", ""), "OIDC client secret")
	fs.StringVar(&c.oidcRedirectURL, "oidc-redirect-url", envOr("GAMEPLANE_OIDC_REDIRECT_URL", ""), "OIDC redirect URL")
	fs.StringVar(&c.oidcDisplayName, "oidc-display-name", envOr("GAMEPLANE_OIDC_DISPLAY_NAME", "Single sign-on"), "label for the OIDC login button (no hostname — shown pre-auth)")
	fs.BoolVar(&c.oidcAutoRedirect, "oidc-auto-redirect", envOr("GAMEPLANE_OIDC_AUTO_REDIRECT", "true") != "false",
		"skip the login page when one SSO provider, from Helm or the dashboard, is the only enabled login method; false always shows the page")
	fs.StringVar(&c.oidcGroupsClaim, "oidc-groups-claim", envOr("GAMEPLANE_OIDC_GROUPS_CLAIM", ""),
		"OIDC claim name containing group memberships; empty defaults to \"groups\"")
	fs.StringVar(&c.oidcDefaultRole, "oidc-default-role", envOr("GAMEPLANE_OIDC_DEFAULT_ROLE", ""),
		"Fallback role for OIDC users when no group matches: \"\" (viewer; refuses new users when no mapping or rule is set), \"deny\", or the name of any role. Helm-only — not DB-overridable.")
	fs.StringVar(&c.oidcRoleMappingAdmin, "oidc-role-mapping-admin", envOr("GAMEPLANE_OIDC_ROLE_MAPPING_ADMIN", ""),
		"Comma-separated IdP group(s) seeding the admin role")
	fs.StringVar(&c.oidcRoleMappingOperator, "oidc-role-mapping-operator", envOr("GAMEPLANE_OIDC_ROLE_MAPPING_OPERATOR", ""),
		"Comma-separated IdP group(s) seeding the operator role")
	fs.StringVar(&c.oidcRoleMappingViewer, "oidc-role-mapping-viewer", envOr("GAMEPLANE_OIDC_ROLE_MAPPING_VIEWER", ""),
		"Comma-separated IdP group(s) seeding the viewer role")
	fs.StringVar(&c.oidcRoleRules, "oidc-role-rules", envOr("GAMEPLANE_OIDC_ROLE_RULES", ""),
		"JSON array of {\"group\",\"role\"} rules seeding the Helm OIDC provider; first matching group wins. Replaces the --oidc-role-mapping-* flags (setting both is an error)")
	fs.StringVar(&c.telemetryEndpoint, "telemetry-endpoint", envOr("GAMEPLANE_TELEMETRY_ENDPOINT", ""), "URL to POST anonymous usage metrics to (empty = the project default)")
	fs.BoolVar(&c.telemetryDisabled, "telemetry-disabled", envOr("GAMEPLANE_TELEMETRY_DISABLED", "") == "true",
		"hard-disable telemetry: nothing is ever sent, whatever the admin toggles say")
	fs.DurationVar(&c.telemetryInterval, "telemetry-interval", envOrDuration("GAMEPLANE_TELEMETRY_INTERVAL", 24*time.Hour),
		"spacing between telemetry reports (minimum 1m; shorter values are for testing only)")
	fs.StringVar(&c.officialModuleSource, "official-module-source", envOr("GAMEPLANE_OFFICIAL_MODULE_SOURCE", ""),
		"name of the official ModuleSource, so telemetry can tell official game modules from custom ones (empty = every module counts as custom)")
	// Like the audit webhook auth, the telemetry ingest token is a
	// credential and only comes from the environment (a mounted Secret),
	// never a flag.
	c.telemetryAuth = envOr("GAMEPLANE_TELEMETRY_AUTH", "")
	// Env-only: the chart sets these from
	// themes.officialSource. Anything but "false" enables the source. The list
	// is comma separated; the key is the PEM public key, set when verify is on.
	c.themesOfficial = themes.OfficialConfig{
		Enabled:         envOr("GAMEPLANE_THEMES_OFFICIAL_SOURCE", "true") != "false",
		URL:             envOr("GAMEPLANE_THEMES_OFFICIAL_URL", ""),
		Themes:          splitCommaList(envOr("GAMEPLANE_THEMES_OFFICIAL_THEMES", "")),
		VerifyEnabled:   envOr("GAMEPLANE_THEMES_OFFICIAL_VERIFY", "false") == "true",
		CosignPublicKey: envOr("GAMEPLANE_THEMES_OFFICIAL_COSIGN_KEY", ""),
	}
	// Local theme sources read only under this directory. Empty (the default)
	// disables local sources, so an admin cannot point the API at any host path.
	fs.StringVar(&c.themesLocalRoot, "themes-local-root", envOr("GAMEPLANE_THEMES_LOCAL_ROOT", ""),
		"directory that local theme sources may read from; empty disables local theme sources")
	fs.BoolVar(&c.clusterOps, "cluster-ops", envOr("GAMEPLANE_CLUSTER_OPS", "") == "true", "enable credential-minting cluster ops (Add node, Download kubeconfig)")
	fs.StringVar(&c.clusterExternalAddress, "cluster-external-address", envOr("GAMEPLANE_CLUSTER_EXTERNAL_ADDRESS", ""),
		"external (node-routable) API server address, e.g. \"1.2.3.4:6443\" or \"https://k8s.example.com:6443\", used in the join command and downloaded kubeconfig instead of the in-cluster ClusterIP; empty = use the in-cluster address (may be unreachable from outside the cluster)")
	fs.StringVar(&c.updateChannel, "update-channel", envOr("GAMEPLANE_UPDATE_CHANNEL", ""), "informational release-channel label shown in the dashboard (mirrors the chart's updates.channel; Gameplane upgrades happen via Helm)")
	secretStringVar(fs, &c.curseforgeAPIKey, "curseforge-api-key", envOr("GAMEPLANE_CURSEFORGE_API_KEY", ""), "CurseForge API key (enables the CurseForge mod-registry provider; empty = hidden)")
	fs.IntVar(&c.auditRetentionDays, "audit-retention-days", envOrInt("GAMEPLANE_AUDIT_RETENTION_DAYS", 0), "delete audit events older than this many days (0 = keep forever)")
	fs.BoolVar(&c.auditKeepUndelivered, "audit-retention-keep-undelivered", envOr("GAMEPLANE_AUDIT_RETENTION_KEEP_UNDELIVERED", "") == "true", "never let audit retention delete events the audit webhook or S3 sink has not delivered yet")
	fs.BoolVar(&c.auditStdout, "audit-stdout", envOr("GAMEPLANE_AUDIT_STDOUT", "") == "true", "also emit each audit event as a structured stdout log line (for external log aggregation)")
	secretStringVar(fs, &c.auditWebhookURL, "audit-webhook-url", envOr("GAMEPLANE_AUDIT_WEBHOOK_URL", ""), "POST each audit event as JSON to this URL (empty = the audit syslog bridge add-on, when it is installed)")
	// The auth header is a credential, so it comes from the environment (a
	// mounted Secret) only — never a flag, since flag values are visible in the
	// pod spec and `ps`.
	c.auditWebhookAuth = envOr("GAMEPLANE_AUDIT_WEBHOOK_AUTH", "")
	// The Steam Web API key is a credential (a mounted Secret), so like the
	// tokens above it comes from the environment only, never a flag.
	c.steamAPIKey = envOr("GAMEPLANE_STEAM_API_KEY", "")
	fs.IntVar(&c.steamCacheMaxEntries, "steam-cache-max-entries", envOrInt("GAMEPLANE_STEAM_CACHE_MAX_ENTRIES", steam.DefaultMaxEntries),
		"maximum in-memory Steam display-name cache entries (non-positive = default)")
	fs.DurationVar(&c.steamCacheTTL, "steam-cache-ttl", envOrDuration("GAMEPLANE_STEAM_CACHE_TTL", steam.DefaultTTL),
		"lifetime of a resolved Steam display name in the in-memory cache (non-positive = default)")
	fs.DurationVar(&c.steamCacheNegativeTTL, "steam-cache-negative-ttl", envOrDuration("GAMEPLANE_STEAM_CACHE_NEGATIVE_TTL", steam.DefaultNegativeTTL),
		"lifetime of an unresolvable Steam ID in the in-memory cache (non-positive = default)")
	fs.DurationVar(&c.steamTimeout, "steam-timeout", envOrDuration("GAMEPLANE_STEAM_TIMEOUT", steam.DefaultTimeout),
		"timeout for each Steam Web API call (non-positive = default)")
	fs.StringVar(&c.auditS3Endpoint, "audit-s3-endpoint", envOr("GAMEPLANE_AUDIT_S3_ENDPOINT", ""), "S3-compatible endpoint host:port (empty = disabled)")
	fs.StringVar(&c.auditS3Bucket, "audit-s3-bucket", envOr("GAMEPLANE_AUDIT_S3_BUCKET", ""), "S3 bucket for audit events (required if endpoint is set)")
	fs.StringVar(&c.auditS3Prefix, "audit-s3-prefix", envOr("GAMEPLANE_AUDIT_S3_PREFIX", ""), "S3 object key prefix (e.g., 'gameplane-audit')")
	fs.StringVar(&c.auditS3Region, "audit-s3-region", envOr("GAMEPLANE_AUDIT_S3_REGION", ""), "S3 region (e.g., 'us-east-1'; defaults to us-east-1 if empty)")
	fs.BoolVar(&c.auditS3Insecure, "audit-s3-insecure", envOr("GAMEPLANE_AUDIT_S3_INSECURE", "") == "true", "removed: plain HTTP to the S3 endpoint is refused; when set, the S3 audit sink stays disabled and an error is logged")
	// S3 credentials come from environment only (mounted Secret), never flags.
	c.auditS3AccessKey = envOr("GAMEPLANE_AUDIT_S3_ACCESS_KEY", "")
	c.auditS3SecretKey = envOr("GAMEPLANE_AUDIT_S3_SECRET_KEY", "")
	fs.StringVar(&c.pkiDir, "pki-dir", envOr("GAMEPLANE_PKI_DIR", ""), "folder with the API's own certificate; the agent-* files are then the certificate from before the install CA and may be missing")
	fs.StringVar(&c.agentCABundle, "agent-ca-bundle", envOr("GAMEPLANE_AGENT_CA", ""), "CA bundle validating agent server certs")
	fs.StringVar(&c.agentClientCert, "agent-client-cert", envOr("GAMEPLANE_AGENT_CLIENT_CERT", ""), "client cert presented to agents")
	fs.StringVar(&c.agentClientKey, "agent-client-key", envOr("GAMEPLANE_AGENT_CLIENT_KEY", ""), "client key presented to agents")
	fs.BoolVar(&c.captureFeatureEnabled, "capture-enabled", envOr("GAMEPLANE_CAPTURE_ENABLED", "") == "true",
		"enable the network capture feature cluster-wide (mirrors the operator's --capture-enabled flag); "+
			"when false, POST /servers/{name}:capture-enable returns 501")
	c.captureDefaultRetentionSecs = envOrInt64("GAMEPLANE_CAPTURE_DEFAULT_RETENTION", 86400)
	c.captureMaxRetentionSecs = envOrInt64("GAMEPLANE_CAPTURE_MAX_RETENTION", 604800)
	fs.IntVar(&c.captureDefaultMaxDurationS, "capture-default-max-duration", envOrInt("GAMEPLANE_CAPTURE_DEFAULT_MAX_DURATION", 300), "default max capture duration in seconds")
	c.captureDefaultMaxSizeBytes = envOrInt64("GAMEPLANE_CAPTURE_DEFAULT_MAX_SIZE", 5368709120)
	fs.Int64Var(&c.filesMaxUploadBytes, "files-max-upload-bytes", envOrInt64("GAMEPLANE_FILES_MAX_UPLOAD_BYTES", 20<<30),
		"maximum size of one file uploaded through files/stream (bytes); Helm files.maxUploadSize")
	fs.Int64Var(&c.backupsMaxUploadBytes, "backups-max-upload-bytes", envOrInt64("GAMEPLANE_BACKUPS_MAX_UPLOAD_BYTES", 20<<30), "largest archive one upload restore accepts (bytes); Helm backups.maxUploadSize")
	fs.IntVar(&c.backupsMaxConcurrentExports, "backups-max-concurrent-exports", 3, "backup downloads that may run at once per namespace; Helm backups.maxConcurrentExports")
	fs.BoolVar(&c.standalone, "standalone", envOr("GAMEPLANE_STANDALONE", "") == "true", "run without a local Kubernetes cluster")
	fs.BoolVar(&c.remoteClusters, "remote-clusters", true, "load remote cluster credentials and connect to registered clusters")
	fs.StringVar(&c.panelKeyFile, "panel-key-file", envOr("GAMEPLANE_PANEL_KEY_FILE", "/data/panel.key"), "persistent standalone credential encryption key file")
	fs.BoolVar(&c.panelKeyProvisioned, "panel-key-provisioned", envOr("GAMEPLANE_PANEL_KEY_PROVISIONED", "") == "true", "require an existing read-only standalone credential key; never generate it")
	fs.StringVar(&c.remoteAllowedCIDRs, "remote-allowed-cidrs", envOr("GAMEPLANE_REMOTE_ALLOWED_CIDRS", ""), "optional comma-separated CIDRs allowed for standalone Kubernetes and gateway connections")
	fs.StringVar(&c.namespace, "namespace", envOr("GAMEPLANE_NAMESPACE", "gameplane-system"),
		"control-plane namespace (in standalone mode, the remote operator's module ConfigMap namespace)")
	fs.StringVar(&c.gameDataStorageClass, "game-data-storage-class", envOr("GAMEPLANE_GAME_DATA_STORAGE_CLASS", ""),
		"StorageClass name for game data PVCs (empty = cluster default)")

	// Trusted proxy networks for client IP extraction. Comma-separated CIDRs.
	// Default: loopback + private ranges, which work out-of-the-box for
	// in-cluster ingress. X-Forwarded-For is read only when the TCP peer is
	// inside one of these ranges; any other peer is itself the client (see
	// auth.ClientIPFromTrustedProxies and docs/security.md).
	fs.StringVar(&c.trustedProxiesRaw, "trusted-proxies", envOr("GAMEPLANE_TRUSTED_PROXIES",
		"127.0.0.0/8,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,169.254.0.0/16,::1/128,fc00::/7,fe80::/10"),
		"comma-separated list of CIDR blocks for trusted reverse proxies; X-Forwarded-For is read only when the TCP peer is in one of these ranges")
	fs.BoolVar(&c.allowNewerSchema, "allow-newer-schema", envOr("GAMEPLANE_ALLOW_NEWER_SCHEMA", "") == "true",
		"start even when the database schema was migrated by a newer API (emergency rollbacks only; see docs/compatibility.md)")
}

// resolveTrustedProxies derives trustedProxies from the parsed --trusted-proxies value. serve calls it right after fs.Parse.
func (c *config) resolveTrustedProxies() { c.trustedProxies = strings.Split(c.trustedProxiesRaw, ",") }

// bundledServiceURL reports whether raw is the https URL of an add-on's
// in-cluster Service svc in namespace ns (svc.ns.svc). The API calls such a
// URL with its own certificate and checks that the add-on answers.
func bundledServiceURL(raw, svc, ns string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && u.Scheme == "https" && u.User == nil && ns != "" &&
		u.Hostname() == svc+"."+ns+".svc"
}

// splitCommaList splits a comma-separated env value into trimmed, non-empty items.
func splitCommaList(v string) []string {
	var out []string
	for _, item := range strings.Split(v, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// dbStartupWait is how long serve waits for PostgreSQL to accept connections.
const dbStartupWait = 30 * time.Second

// defaultSQLiteDSN is the database used when neither --db-dsn nor
// GAMEPLANE_DB_DSN is set.
const defaultSQLiteDSN = "file:/data/gameplane.db?_pragma=journal_mode(WAL)"

// secretStringFlag is a string flag whose default comes from the environment
// and can hold a credential, such as a database password inside a DSN. The
// flag package prints a default in --help when String differs from the zero
// value's String, so String never returns the value.
type secretStringFlag struct{ target *string }

func (secretStringFlag) String() string { return "" }

func (f secretStringFlag) Set(v string) error {
	*f.target = v
	return nil
}

// secretStringVar is fs.StringVar for a value that --help must not print.
func secretStringVar(fs *flag.FlagSet, target *string, name, value, usage string) {
	*target = value
	fs.Var(secretStringFlag{target: target}, name, usage)
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

// newLogger builds the process logger at the given level. Unknown values
// degrade to info — a typo in a manifest shouldn't take the API down.
func newLogger(level string) *slog.Logger {
	return slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: parseLogLevel(level)}))
}

// parseLogLevel maps a --log-level value to a slog.Level, defaulting to
// info for unknown values.
func parseLogLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// envOrInt reads an integer env var, falling back to def when unset or
// unparseable (a malformed value shouldn't crash startup — it degrades to
// the safe default).
func envOrInt(key string, def int) int {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

// envOrDuration reads a duration env var ("24h", "30m"), falling back to def
// when unset or unparseable, like envOrInt.
func envOrDuration(key string, def time.Duration) time.Duration {
	if v, ok := os.LookupEnv(key); ok {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// envOrInt64 reads a 64-bit integer env var, falling back to def when unset or
// unparseable (a malformed value shouldn't crash startup — it degrades to
// the safe default).
func envOrInt64(key string, def int64) int64 {
	if v, ok := os.LookupEnv(key); ok {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return def
}

// parseRoleMapping parses a comma-separated list of group names, trimming
// whitespace and rejecting empty entries.
func parseRoleMapping(csv string) ([]string, error) {
	if csv == "" {
		return nil, nil
	}
	out := make([]string, 0, 4)
	for _, g := range strings.Split(csv, ",") {
		g = strings.TrimSpace(g)
		if g == "" {
			return nil, errors.New("empty entry detected (check for consecutive commas or leading/trailing commas)")
		}
		out = append(out, g)
	}
	return out, nil
}

// validateOIDCDefaultRole accepts "" (viewer), "deny", or any non-blank role
// name. Whether the role exists is checked at sign-in, not here (OD-2).
func validateOIDCDefaultRole(role string) error {
	if role != "" && strings.TrimSpace(role) == "" {
		return errors.New("invalid --oidc-default-role: must not be blank (accepted: '', 'deny', or a role name)")
	}
	return nil
}

// parseOIDCRoleRules parses the --oidc-role-rules JSON array of {group, role}
// objects. An empty string or an empty array gives nil (mapping off). Unknown
// fields, a blank group or role, and trailing data are errors. Group and role
// are trimmed.
func parseOIDCRoleRules(raw string) ([]auth.RoleRule, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	var rules []auth.RoleRule
	if err := dec.Decode(&rules); err != nil {
		return nil, fmt.Errorf("decode JSON array of {group, role}: %w", err)
	}
	if dec.More() {
		return nil, errors.New("unexpected data after the JSON array")
	}
	for i := range rules {
		rules[i].Group = strings.TrimSpace(rules[i].Group)
		rules[i].Role = strings.TrimSpace(rules[i].Role)
		if rules[i].Group == "" {
			return nil, fmt.Errorf("rule %d: group must not be blank", i)
		}
		if rules[i].Role == "" {
			return nil, fmt.Errorf("rule %d: role must not be blank", i)
		}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	return rules, nil
}

// bodyLimit wraps every request body in MaxBytesReader so a decoder
// that forgets its own cap still can't exhaust memory. The upload proxy
// path (/servers/*/files/upload) is exempt because it streams multi-MiB
// files to the agent — MaxBytesReader is *authoritative*: once wrapped
// at 1 MiB, re-wrapping at 64 MiB downstream doesn't raise the ceiling.
func bodyLimit(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Body != nil && !isUploadPath(req.URL.Path) {
				req.Body = http.MaxBytesReader(w, req.Body, maxBytes)
			}
			next.ServeHTTP(w, req)
		})
	}
}

// isUploadPath matches the routes that legitimately accept large bodies.
// Keep the list tight — anything else should be capped by bodyLimit.
// files/write and mods/upload must be exempt too: bodyLimit's
// MaxBytesReader is authoritative (main.go's bodyLimit doc comment), so
// leaving them capped at 1 MiB here makes the proxy's own 64 MiB
// (httpProxy default, files/write) and 512 MiB (mods/upload) ceilings
// dead code — see F-075. files/stream is exempt for the same reason; the
// proxy caps it itself at the configured files.maxUploadSize
// (MaxBytesReader in ws.httpProxyLimit).
func isUploadPath(path string) bool {
	// Archive uploads (spec 041) are capped by backups.maxUploadSize in the handler.
	if path == "/restores:upload" {
		return true
	}
	if !strings.HasPrefix(path, "/servers/") {
		return false
	}
	// /servers/{name}/files/upload, /servers/{name}/files/write,
	// /servers/{name}/files/stream, /servers/{name}/mods/upload
	return strings.HasSuffix(path, "/files/upload") ||
		strings.HasSuffix(path, "/files/write") ||
		strings.HasSuffix(path, "/files/stream") ||
		strings.HasSuffix(path, "/files/editwrite") ||
		strings.HasSuffix(path, "/mods/upload")
}

// secureHeaders sets hardening response headers on every API reply. The
// API only returns JSON, never HTML, so the CSP is locked down to
// "nothing renders" — if a bug ever caused an HTML reply to slip out,
// the browser would refuse to execute scripts or open iframes.
//
// Frame-ancestors 'none' is the modern replacement for X-Frame-Options;
// we set both for older browsers. HSTS is set with a long max-age plus
// includeSubDomains so the dashboard origin and any sub-origins stick
// to HTTPS on repeat visits.
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h := w.Header()
		h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		next.ServeHTTP(w, req)
	})
}

// canonicalRoutePath keeps chi and the authorization middleware on the
// same path. A literal wildcard in a workload binding can leave RawPath
// equal to Path even without escapes. Preserve that spelling and reject
// any routing hint that disagrees with the decoded path.
func canonicalRoutePath(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if raw := req.URL.RawPath; raw != "" {
			if raw != req.URL.Path {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			req.URL.RawPath = ""
		}
		next.ServeHTTP(w, req)
	})
}

// mutationRateLimit applies MutationLimiter to POST/PUT/PATCH/DELETE only.
// Authenticated reads are unrestricted (the dashboard polls at 5s on
// several tabs, which would burn through any reasonable bucket).
func mutationRateLimit(next http.Handler) http.Handler {
	mw := auth.MutationLimiter.Middleware(next)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// SFTP session requests arrive from the SFTP pod's address, so they are limited per
		// session by auth.SFTPSessionLimiter instead of this per-IP cap.
		if _, ok := auth.SFTPCallerFromContext(req.Context()); ok {
			next.ServeHTTP(w, req)
			return
		}
		switch req.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			mw.ServeHTTP(w, req)
		default:
			next.ServeHTTP(w, req)
		}
	})
}

// requestTimeout wraps chi's middleware.Timeout(d) but exempts streaming
// and large-transfer requests from the deadline. chi.Timeout races the
// handler against a timer and, on expiry, unconditionally calls
// w.WriteHeader(504) in a deferred func — fine for a normal
// request/response route (real DoS protection), but wrong for a
// connection that's *supposed* to stay open past d: the WebSocket routes
// (ws.Mount), the /events SSE feed (handlers.MountEvents), and the
// file/log/capture download and upload proxies (isLargeTransferPath) all
// stream off req.Context() for as long as the transfer takes, so
// chi.Timeout would force-close every one of them at d regardless of
// whether they're still actively serving data (F-074), and then log a
// "superfluous response.WriteHeader call" once the real handler's next
// write lands after the deadline already fired. nginx in front of this
// already gives these routes a much longer read timeout, so the
// app-layer cap is simply the wrong layer for them — they get no
// deadline here. File-editor writes have their own shorter limit.
func requestTimeout(d time.Duration) func(http.Handler) http.Handler {
	timeoutMW := middleware.Timeout(d)
	return func(next http.Handler) http.Handler {
		timedNext := timeoutMW(next)
		writeLimit := min(d, 30*time.Second)
		writeNext := middleware.Timeout(writeLimit)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodPost && strings.HasPrefix(req.URL.Path, "/servers/") && strings.HasSuffix(req.URL.Path, "/files/write") {
				// A context deadline alone cannot interrupt a stalled request-body read.
				rc := http.NewResponseController(w)
				if err := rc.SetReadDeadline(time.Now().Add(writeLimit)); err == nil {
					defer func() { _ = rc.SetReadDeadline(time.Time{}) }()
				}
				writeNext.ServeHTTP(w, req)
				return
			}
			if isStreamingRequest(req) {
				next.ServeHTTP(w, req)
				return
			}
			timedNext.ServeHTTP(w, req)
		})
	}
}

// streamRecheckInterval is how long an open stream can outlive the session,
// permissions or server grant it was opened with.
// A tick and its bounded SQL/Kubernetes revalidation together fit the
// five-second revocation deadline, including slow or failed reads.
const streamRecheckInterval = 2500 * time.Millisecond

// revalidateStreams re-checks every streaming request each
// interval, on every database driver: the session or SFTP session it was opened
// with, the user's role and permissions, and the server grant the RBAC middleware
// bound. A failed check cancels the request context, which closes the stream.
func revalidateStreams(sessions *auth.SessionStore, fetch rbac.ServerFetcher, interval time.Duration) func(http.Handler) http.Handler {
	return sessions.RevalidateStreams(requiresRevalidation, interval, rbac.StreamGrantValidator(fetch))
}

// Credential checks are independent of the handshake parser and the timeout.
// Even a bounded read can outlive revocation while a file pod starts up or a
// log backend waits for data.
func requiresRevalidation(req *http.Request) bool {
	path := req.URL.Path
	if strings.HasPrefix(path, "/ws/servers/") || rbac.IsSystemLogRequest(req) || isStreamingRequest(req) {
		return true
	}
	if !strings.HasPrefix(path, "/servers/") {
		return false
	}
	if _, _, file := rbac.FileActionForRoute(req.Method, path); file {
		return true
	}
	return req.Method == http.MethodGet && (strings.HasSuffix(path, "/logs/history") ||
		strings.HasSuffix(path, "/logs/pod/history") || strings.HasSuffix(path, "/logs/pod/tail"))
}

// isStreamingRequest selects requests with a separate timeout policy.
func isStreamingRequest(req *http.Request) bool {
	if req.Method == http.MethodGet && strings.HasPrefix(req.URL.Path, "/ws/servers/") {
		// Match the repeated and comma-separated tokens accepted by websocket.Accept.
		for _, line := range req.Header.Values("Upgrade") {
			for token := range strings.SplitSeq(line, ",") {
				if strings.EqualFold(strings.TrimSpace(token), "websocket") {
					return true
				}
			}
		}
	}
	if req.Method == http.MethodGet && req.URL.Path == "/events" {
		return true
	}
	return isLargeTransferPath(req.Method, req.URL.Path)
}

// isMetricsStream reports whether the request metrics count req as a stream.
// Following a system log keeps the app-wide timeout but runs until it, so its
// duration says nothing about how fast the API answers.
func isMetricsStream(req *http.Request) bool {
	return isStreamingRequest(req) || req.Method == http.MethodGet &&
		strings.HasPrefix(req.URL.Path, "/admin/system-logs/") && req.URL.Query().Get("follow") == "true"
}

// isLargeTransferPath reports whether req is one of the file/log/capture
// download or upload proxies, or the audit export — routes whose
// duration is bounded by client bandwidth, not app logic, so the 60s
// app-wide DoS timeout is the wrong layer for them (see F-074). These
// share req.Context() with the agent-proxy io.Copy in ws/dialer.go and
// the capture/audit download paths, so cutting the context here
// truncates an in-flight transfer instead of just refusing a slow
// request up front.
func isLargeTransferPath(method, path string) bool {
	if method == http.MethodGet {
		if path == "/admin/audit/export" {
			return true
		}
		// Backup archive downloads (spec 041) stream for as long as the worker takes.
		if strings.HasPrefix(path, "/backups/") && strings.HasSuffix(path, ":download") {
			return true
		}
		if !strings.HasPrefix(path, "/servers/") {
			return false
		}
		return strings.HasSuffix(path, "/files/download") ||
			strings.HasSuffix(path, "/files/archive") ||
			strings.HasSuffix(path, "/logs/download") ||
			strings.HasSuffix(path, ":capture-file")
	}
	if method == http.MethodPost && path == "/restores:upload" {
		// Archive uploads (spec 041) stream the whole body to the receiver on req.Context().
		return true
	}
	if method == http.MethodPost && strings.HasPrefix(path, "/servers/") {
		// Editor saves stay here for stream revalidation. requestTimeout
		// applies their separate 30s deadline before the stream exemption.
		// Uploads stream their body on req.Context(). URL installs also
		// wait for the agent's download and extraction, which may exceed 60s.
		return strings.HasSuffix(path, "/files/upload") ||
			strings.HasSuffix(path, "/files/archive") ||
			strings.HasSuffix(path, "/files/write") ||
			strings.HasSuffix(path, "/mods/upload") ||
			strings.HasSuffix(path, "/mods/install") ||
			// An SFTP edit session copies the whole current file when it
			// opens and fsyncs it when it commits.
			strings.HasSuffix(path, "/files/editopen") ||
			strings.HasSuffix(path, "/files/editcommit")
	}
	if method == http.MethodPut && strings.HasPrefix(path, "/servers/") {
		// files/stream and files/editwrite stream one file body on
		// req.Context() for as long as the client uploads.
		return strings.HasSuffix(path, "/files/stream") ||
			strings.HasSuffix(path, "/files/editwrite")
	}
	if method == http.MethodDelete && strings.HasPrefix(path, "/servers/") {
		// Aborting an edit session waits for its running write to stop.
		return strings.HasSuffix(path, "/files/editabort")
	}
	return false
}
