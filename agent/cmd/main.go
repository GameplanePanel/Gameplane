// Package main runs the Gameplane agent sidecar.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/GameplanePanel/gameplane/agent/internal/actions"
	"github.com/GameplanePanel/gameplane/agent/internal/archive"
	"github.com/GameplanePanel/gameplane/agent/internal/auth"
	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/console"
	"github.com/GameplanePanel/gameplane/agent/internal/files"
	"github.com/GameplanePanel/gameplane/agent/internal/heartbeat"
	"github.com/GameplanePanel/gameplane/agent/internal/lifecycle"
	"github.com/GameplanePanel/gameplane/agent/internal/logs"
	"github.com/GameplanePanel/gameplane/agent/internal/metrics"
	"github.com/GameplanePanel/gameplane/agent/internal/mods"
	"github.com/GameplanePanel/gameplane/agent/internal/players"
	"github.com/GameplanePanel/gameplane/agent/internal/quiesce"
	"github.com/GameplanePanel/gameplane/agent/internal/rcon"
	"github.com/GameplanePanel/gameplane/agent/internal/sshshim"
	"github.com/GameplanePanel/gameplane/agent/internal/status"
	"github.com/GameplanePanel/gameplane/agent/internal/target"
	"github.com/GameplanePanel/gameplane/agent/internal/usage"
	"github.com/GameplanePanel/gameplane/pki"
)

// Version is overridden at build time via -ldflags.
var Version = "dev"

// main is the entrypoint for the Gameplane sidecar agent process.
func main() {
	// The operator installs this binary as "ssh" in restic pods for sftp:
	// backup repositories (see internal/sshshim).
	if filepath.Base(os.Args[0]) == "ssh" {
		os.Exit(sshshim.Main(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 2 && os.Args[1] == "install-ssh" {
		if err := sshshim.Install(os.Args[2]); err != nil {
			fmt.Fprintf(os.Stderr, "install-ssh: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) > 1 && os.Args[1] == "recovery-build" {
		os.Exit(recoveryBuild(os.Args[2:], os.Stdout, os.Stderr, "/dev"))
	}
	if len(os.Args) > 1 && os.Args[1] == "archive-worker" {
		os.Exit(archive.Main(context.Background(), os.Args[2:], os.Stderr))
	}
	var (
		addr           string
		metricsAddr    string
		dataRoot       string
		rconHost       string
		rconPort       int
		rconPassFile   string
		rconEnabled    bool
		rconProtocol   string
		gameLogPath    string
		certFile       string
		keyFile        string
		clientCAFile   string
		serverName     string
		serverUID      string
		templateName   string
		gameName       string
		capsJSON       string
		cliPipe        string
		logLevel       string
		maxUploadBytes int64
		filesOnly      bool
		chownUID       int
		chownGID       int
		chownFrom      string
		handOverOnly   bool
	)
	flag.StringVar(&addr, "addr", ":8090", "HTTP listen address")
	flag.StringVar(&metricsAddr, "metrics-addr", envOr("GAMEPLANE_METRICS_ADDR", ":9090"),
		"listen address for the Prometheus metrics endpoint, separate from --addr and served "+
			"over mTLS to the monitoring certificate only (empty = metrics not served); --addr's "+
			"control mux never carries /metrics, so this port is what a PodMonitor scrapes")
	flag.StringVar(&dataRoot, "data-root", "/data", "path under which file ops are rooted")
	flag.StringVar(&rconHost, "rcon-host", "127.0.0.1", "RCON host (loopback in the pod)")
	flag.IntVar(&rconPort, "rcon-port", 25575, "RCON port")
	flag.StringVar(&rconPassFile, "rcon-password-file", "", "path to file holding the RCON password")
	flag.BoolVar(&rconEnabled, "rcon-enabled", envOr("GAMEPLANE_RCON_ENABLED", "true") != "false",
		"whether the game exposes RCON; when false, RCON-backed endpoints degrade instead of dialing")
	flag.StringVar(&rconProtocol, "rcon-protocol", envOr("GAMEPLANE_RCON_PROTOCOL", "source"),
		"RCON wire protocol: source (Valve/Minecraft packet framing), telnet (line-based, e.g. 7 Days to Die), "+
			"websocket (Rust WebRcon), battleye (BattlEye RCon, e.g. DayZ/Arma), satisfactory (Satisfactory "+
			"Dedicated Server's HTTPS function-call API), palworld (Palworld Dedicated Server's REST admin API, "+
			"replacing its deprecated source RCON), nuclearoption (Nuclear Option remote-command protocol), "+
			"rest (generic HTTP/JSON admin API, e.g. FiveM txAdmin or Farming Simulator 25), or cli (container stdin/PTY). "+
			"Unset or unrecognized falls back to source for back-compat.")
	flag.StringVar(&cliPipe, "cli-pipe", envOr("GAMEPLANE_CLI_PIPE", "/var/run/gameplane/console.pipe"),
		"path to FIFO stdin pipe for CLI console protocol")
	flag.StringVar(&gameLogPath, "game-log-path", "", "path to the game container's log file (for /logs/tail)")
	flag.StringVar(&certFile, "tls-cert", "", "server TLS cert (PEM)")
	flag.StringVar(&keyFile, "tls-key", "", "server TLS key (PEM)")
	flag.StringVar(&clientCAFile, "tls-client-ca", "", "CA that signs API client certs")
	flag.StringVar(&serverName, "server-name", envOr("GAMEPLANE_SERVER_NAME", ""), "owning GameServer name")
	flag.StringVar(&serverUID, "server-uid", envOr("GAMEPLANE_SERVER_UID", ""), "immutable owning GameServer UID for versioned routes")
	flag.StringVar(&templateName, "template", envOr("GAMEPLANE_TEMPLATE", ""), "GameTemplate name")
	flag.StringVar(&gameName, "game", envOr("GAMEPLANE_GAME", ""), "game identifier")
	flag.StringVar(&capsJSON, "capabilities", envOr("GAMEPLANE_CAPABILITIES", ""),
		"declared game capabilities (JSON, from GameTemplate spec.capabilities)")
	flag.StringVar(&logLevel, "log-level", envOr("GAMEPLANE_LOG_LEVEL", "info"),
		"log verbosity: debug, info, warn, or error")
	flag.Int64Var(&maxUploadBytes, "max-upload-bytes", files.DefaultMaxUploadBytes,
		"size limit in bytes for one /files/stream upload (Helm files.maxUploadSize)")
	flag.BoolVar(&filesOnly, "files-only", false,
		"serve only /files/*, /healthz and metrics (file-only pod for a stopped server)")
	flag.IntVar(&chownUID, "chown-uid", -1,
		"game uid that /files/chown may set (the operator passes it only with the CHOWN capability; 0 or -1 disables chown)")
	flag.IntVar(&chownGID, "chown-gid", -1,
		"game gid that /files/chown may set besides the agent's own groups (-1 for none)")
	flag.StringVar(&chownFrom, "chown-from-uid", "",
		"comma-separated former game uids whose files go to --chown-uid at start (agent ids always do)")
	flag.BoolVar(&handOverOnly, "hand-over-only", false,
		"hand the data root over to --chown-uid, then exit: 0 when every entry moved, 1 otherwise "+
			"(the operator runs it as an init container when the game uid changed, so the game waits for it)")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: parseLogLevel(logLevel)}))
	slog.SetDefault(logger)

	if handOverOnly {
		if err := handOverFiles(logger, dataRoot, chownUID, chownGID, chownFrom, true); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if chownUID > 0 {
		// The ordinary repair of what the agent wrote runs in the background.
		// A move from a former game uid already ran to completion in the
		// init container (--hand-over-only) before the game started.
		go func() { _ = handOverFiles(logger, dataRoot, chownUID, chownGID, chownFrom, false) }()
	}

	if err := validateTLSFlags(certFile, keyFile); err != nil {
		logger.Error("tls flags", "err", err)
		os.Exit(1)
	}

	authCheck, err := auth.New(auth.Config{ClientCAFile: clientCAFile})
	if err != nil {
		logger.Error("auth setup", "err", err)
		os.Exit(1)
	}

	// Declared capabilities drive players/quiesce. A malformed blob
	// degrades to "nothing declared" (built-in fallbacks for known
	// games) rather than crashing the sidecar.
	capSpec, err := caps.Parse(capsJSON)
	if err != nil {
		logger.Warn("capabilities ignored", "err", err)
		capSpec = nil
	}
	var playerActions *caps.PlayerActions
	var quiesceSpec *caps.Quiesce
	var lifecycleSpec *caps.Lifecycle
	var actionSpecs []caps.ServerAction
	var statusSpec *caps.Status
	var modsSpec *caps.Mods
	if capSpec != nil {
		playerActions = capSpec.Players
		quiesceSpec = capSpec.Quiesce
		lifecycleSpec = capSpec.Lifecycle
		actionSpecs = capSpec.Actions
		statusSpec = capSpec.Status
		modsSpec = capSpec.Mods
	}

	password := rcon.PasswordFromFile(dataRoot, rconPassFile, os.Getenv("GAMEPLANE_RCON_PROJECTED_PASSWORD") == "true")
	var transport rcon.Executor
	switch {
	case !rconEnabled:
		// The game declares no RCON (e.g. consoleMode pty/none). Dialing
		// 127.0.0.1:25575 would just fail on every request; the Disabled
		// client makes that explicit so handlers degrade cleanly.
		transport = rcon.Disabled{}
	case strings.EqualFold(rconProtocol, "telnet"):
		transport = rcon.NewTelnet(rconHost, rconPort, password)
	case strings.EqualFold(rconProtocol, "websocket"):
		transport = rcon.NewWebSocket(rconHost, rconPort, password)
	case strings.EqualFold(rconProtocol, "battleye"):
		transport = rcon.NewBattlEye(rconHost, rconPort, password)
	case strings.EqualFold(rconProtocol, "satisfactory"):
		transport = rcon.NewSatisfactory(rconHost, rconPort, password)
	case strings.EqualFold(rconProtocol, "palworld"):
		transport = rcon.NewPalworld(rconHost, rconPort, password)
	case strings.EqualFold(rconProtocol, "nuclearoption"):
		transport = rcon.NewNuclearOption(rconHost, rconPort, password)
	case strings.EqualFold(rconProtocol, "rest"):
		transport = rcon.NewREST(rconHost, rconPort, password, rcon.WithGame(gameName))
	case strings.EqualFold(rconProtocol, "cli"):
		transport = rcon.NewCLI(rconHost, rconPort, password, rcon.WithPipePath(cliPipe))
	default:
		// "source", empty, or anything unrecognized: back-compat default.
		transport = rcon.New(rconHost, rconPort, password)
	}

	flushOnly := rconEnabled && capSpec != nil && capSpec.BackupFlush == "minecraft-save-all" && gameName == "minecraft-java" && capSpec.Quiesce == nil
	commands := rcon.NewCommands(transport)
	rconClient := transport
	if quiesceSpec != nil || flushOnly {
		rconClient = commands
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	// Prometheus metrics are served by the separate listener below,
	// never on this mTLS control mux: Prometheus has no agent client cert
	// and isn't meant to be trusted with the console/files/RCON routes that
	// cert would also unlock.

	statusSource := status.NewForGame(rconClient, statusSpec, gameName, rconProtocol)
	routes := protectedRoutes{
		dataRoot:       dataRoot,
		gameLogPath:    gameLogPath,
		maxUploadBytes: maxUploadBytes,
		rconClient:     rconClient,
		commands:       commands,
		gameName:       gameName,
		mountMods:      mods.Routes(dataRoot, modsSpec),
		playerActions:  playerActions,
		quiesceSpec:    quiesceSpec,
		lifecycleSpec:  lifecycleSpec,
		actionSpecs:    actionSpecs,
		statusSource:   statusSource,
		filesOnly:      filesOnly,
		chownUID:       chownUID,
		chownGID:       chownGID,
	}
	// Each group of routes belongs to one caller: a stolen operator certificate
	// opens no console, and a stolen API certificate pauses no game.
	r.Group(func(protected chi.Router) {
		protected.Use(authCheck.Only(pki.RoleAPI))
		routes.mount(protected)
	})
	r.Group(func(protected chi.Router) {
		protected.Use(authCheck.Only(pki.RoleOperator))
		routes.mountOperator(protected)
	})
	r.Route("/v1/targets/{uid}", func(protected chi.Router) {
		protected.Use(authCheck.Only(pki.RoleAPI, pki.RoleGateway), target.Guard(serverUID))
		routes.mount(protected)
		if !filesOnly {
			statusSource.MountScoped(protected.With(middleware.Timeout(30 * time.Second)))
		}
	})
	// A file-only pod serves no game routes, so the pod-bound backup routes
	// (quiesce, identity) are not mounted there either.
	if !filesOnly {
		// Backups bind save-off/save-on to the process they prepared. The service
		// may already route to a replacement pod, which must reject the old UID.
		for _, version := range []string{"v1", "v2"} {
			r.Route("/"+version+"/pods/{uid}", func(protected chi.Router) {
				protected.Use(authCheck.Only(pki.RoleOperator), target.Guard(envOr("GAMEPLANE_POD_UID", "")), middleware.Timeout(30*time.Second))
				protected.Get("/identity", func(w http.ResponseWriter, _ *http.Request) {
					if version == "v2" && flushOnly {
						w.Header().Set("Gameplane-Backup-Mode", "flush-only")
					}
					if version == "v2" {
						// Tells the operator that this agent can be moved to a
						// certificate of the install CA.
						w.Header().Set("Gameplane-Caller-Check", "true")
					}
					w.WriteHeader(http.StatusNoContent)
				})
				if version == "v2" {
					quiesce.MountVerified(protected, commands, gameName, quiesceSpec)
					if flushOnly {
						quiesce.MountMinecraftFlush(protected, commands)
					}
				} else {
					quiesce.Mount(protected, commands, gameName, quiesceSpec)
				}
			})
		}
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}
	srv.TLSConfig, err = auth.ServerTLS(certFile, keyFile, clientCAFile,
		auth.Allow(authCheck.Refused, pki.RoleAPI, pki.RoleOperator, pki.RoleGateway))
	if err != nil {
		logger.Error("tls setup", "err", err)
		os.Exit(1)
	}
	prometheus.MustRegister(authCheck.Collector())

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	usageReader := usage.New(usage.Config{
		DataDir:            dataRoot,
		ProcMode:           envOr("GAMEPLANE_USAGE_PROC", "") == "1",
		CPULimitMillicores: envInt("GAMEPLANE_CPU_LIMIT_MILLICORES"),
		MemLimitBytes:      envInt("GAMEPLANE_MEM_LIMIT_BYTES"),
	})
	go usageReader.MonitorDisk(ctx)

	// A file-only pod runs next to a stopped game: it must not poll RCON,
	// write status.agent or heartbeat for a server that is not running.
	if !filesOnly {
		// Prometheus metrics for per-server resource usage and player counts.
		// Registered with the default registry so promhttp.Handler() picks it up.
		m := metrics.New()
		prometheus.MustRegister(statusSource)
		go statusSource.Run(ctx)

		// Resource usage: in proc mode (the operator shares the pod's PID
		// namespace and sets GAMEPLANE_USAGE_PROC) the agent reports the game
		// process's CPU/memory from /proc and uses the operator-supplied limits
		// as the denominator; otherwise it falls back to its own cgroup.
		go heartbeat.Run(ctx, heartbeat.Config{
			ServerName:   serverName,
			PodUID:       os.Getenv("GAMEPLANE_POD_UID"),
			Template:     templateName,
			Game:         gameName,
			Version:      Version,
			RCON:         rconClient,
			RCONProtocol: rconProtocol,
			Interval:     20 * time.Second,
			PlayerList: func() *caps.PlayerList {
				if playerActions != nil {
					return playerActions.List
				}
				return nil
			}(),
			PlayerQuery: func() *caps.PlayerQuery {
				if playerActions != nil {
					return playerActions.Query
				}
				return nil
			}(),
			QueryHost: rconHost,
			Usage:     usageReader,
			Metrics:   m,
		})
	}

	go func() {
		logger.Info("agent listening", "addr", addr, "version", Version)
		if err := srv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	// Prometheus metrics get their own mTLS listener, so the certificate of a
	// scraper never unlocks the control mux above.
	var metricsSrv *http.Server
	if metricsAddr != "" {
		if metricsAddr == addr {
			logger.Error("--metrics-addr must differ from --addr", "addr", addr)
			os.Exit(1)
		}
		metricsSrv, err = newMonitoredServer(metricsAddr,
			pki.FileSource{Cert: certFile, Key: keyFile, CA: clientCAFile}, authCheck.Refused)
		if err != nil {
			logger.Error("metrics tls setup", "err", err)
			os.Exit(1)
		}
		go func() {
			logger.Info("metrics listening", "addr", metricsAddr)
			// Unlike the control listener above, a failure here (most often
			// the game container's own process binding this port first: the
			// agent shares the pod's network namespace with it, and this
			// listener's port is only ever configured by the operator, not
			// by the game template) must not exit the process — metrics are
			// optional, and taking down the mTLS control plane over them
			// would break console/files/RCON for a game that merely happens
			// to use this TCP port for something else.
			if err := metricsSrv.ListenAndServeTLS("", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				logger.Error("metrics listen: Prometheus metrics will be unavailable", "err", err)
			}
		}()
	}

	<-ctx.Done()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = srv.Shutdown(shutdownCtx)
	if metricsSrv != nil {
		_ = metricsSrv.Shutdown(shutdownCtx)
	}
}

// protectedRoutes carries what the mTLS-protected control routes are built
// from. It exists so the same mounting code serves the full agent and the
// --files-only pod, and can be exercised by tests without running main.
type protectedRoutes struct {
	dataRoot       string
	gameLogPath    string
	maxUploadBytes int64
	rconClient     rcon.Executor
	commands       *rcon.Commands
	gameName       string
	mountMods      func(chi.Router)
	playerActions  *caps.PlayerActions
	quiesceSpec    *caps.Quiesce
	lifecycleSpec  *caps.Lifecycle
	actionSpecs    []caps.ServerAction
	statusSource   *status.Source
	filesOnly      bool
	// chownUID and chownGID are the game owner /files/chown may set; -1 disables it.
	chownUID int
	chownGID int
}

// mount registers the protected routes on protected. A files-only pod stops
// after the file browser: console, logs, mods, players, actions and status are
// not served there.
func (p protectedRoutes) mount(protected chi.Router) {
	// Console/Logs open long-lived WebSockets and Mods installs can run
	// well past a short request deadline (a large download bounded by
	// its own HTTP client timeout, not the router's). None of these are
	// ordinary bounded REST calls, so they're mounted without
	// middleware.Timeout (F-103): applying a request-scoped deadline to
	// them force-closes the socket / aborts the download every time the
	// deadline elapses, regardless of whether the stream is still healthy.
	files.Mount(protected, p.dataRoot, files.WithMaxUploadBytes(p.maxUploadBytes),
		files.WithSharedGroup(files.DetectSharedGroup()), files.WithChown(p.chownUID, p.chownGID))
	if p.filesOnly {
		return
	}
	logs.Mount(protected, p.dataRoot, p.gameLogPath)
	console.Mount(protected, p.rconClient)
	p.mountMods(protected)

	protected.Group(func(bounded chi.Router) {
		bounded.Use(middleware.Timeout(30 * time.Second))
		players.Mount(bounded, p.rconClient, p.gameName, p.playerActions, p.dataRoot)
		actions.Mount(bounded, p.rconClient, p.gameName, p.actionSpecs)
		p.statusSource.Mount(bounded)
	})
}

// mountOperator registers the routes that only the operator calls: pausing
// saves for a backup and the module's stop sequence. A files-only pod runs
// next to a stopped game and has neither.
func (p protectedRoutes) mountOperator(protected chi.Router) {
	if p.filesOnly {
		return
	}
	bounded := protected.With(middleware.Timeout(30 * time.Second))
	quiesce.Mount(bounded, p.commands, p.gameName, p.quiesceSpec)
	lifecycle.Mount(bounded, p.rconClient, p.gameName, p.lifecycleSpec)
}

// errTLSFlagsMissing reports that --tls-cert or --tls-key is not set.
var errTLSFlagsMissing = errors.New("--tls-cert and --tls-key are required")

// validateTLSFlags rejects a start without a certificate: the agent serves
// mTLS only.
func validateTLSFlags(cert, key string) error {
	if cert == "" || key == "" {
		return errTLSFlagsMissing
	}
	return nil
}

// envOr returns the environment variable value for key if set, or fallback otherwise.
func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}

// handOverFiles gives the game's user the files under dataRoot that an agent
// wrote or a former game user owns (files.HandOver), logs the outcome and
// returns the first error. The agent runs it in the background: a large data
// folder takes a while, and the game and the file browser do not wait for
// it. With --hand-over-only it runs alone (beforeStart), in the init
// container that holds the game back after a change of game uid.
func handOverFiles(logger *slog.Logger, dataRoot string, uid, gid int, from string, beforeStart bool) error {
	if uid <= 0 {
		logger.Info("no game uid to hand files to")
		return nil
	}
	var fromUIDs []int
	for f := range strings.SplitSeq(from, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil {
			logger.Warn("ignoring bad --chown-from-uid value", "value", f)
			continue
		}
		fromUIDs = append(fromUIDs, n)
	}
	handOver := files.HandOver
	if beforeStart {
		handOver = files.HandOverBeforeStart
	}
	changed, err := handOver(dataRoot, uid, gid, fromUIDs)
	if err != nil {
		logger.Warn("hand files to the game user", "uid", uid, "changed", changed, "err", err)
		return fmt.Errorf("hand files to uid %d: %w", uid, err)
	}
	logger.Info("handed files to the game user", "uid", uid, "changed", changed)
	return nil
}

// parseLogLevel maps a --log-level value to a slog.Level. Unknown values
// degrade to info — a typo in a manifest shouldn't crash the sidecar.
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

// envInt parses an integer env var, returning 0 when unset or unparseable.
func envInt(key string) int64 {
	if v, err := strconv.ParseInt(os.Getenv(key), 10, 64); err == nil {
		return v
	}
	return 0
}
