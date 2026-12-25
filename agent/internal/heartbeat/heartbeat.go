// Package heartbeat periodically patches the owning GameServer's
// status.agent.{lastHeartbeat, playersOnline, playersMax, gameVersion} —
// plus resource usage — so the control plane can distinguish "pod ready"
// from "game actually up" and surface live resource usage without a
// cluster metrics pipeline. In proc mode (the production default) the
// reported cpu/memory/disk usage is the game process(es)' own usage, read
// from /proc with the agent's own process subtree and the pause process
// excluded — not the agent's usage. Cgroup mode, a fallback for older
// clusters, reports the whole pod's usage instead.
//
// The agent uses its in-pod ServiceAccount to authenticate to the
// Kubernetes API directly; no traffic flows through the Gameplane API
// for this. The operator must grant the agent's SA permission to
// update gameservers/status — wired up during agent-injection.
package heartbeat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/GameplanePanel/gameplane/agent/internal/a2s"
	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/metrics"
	"github.com/GameplanePanel/gameplane/agent/internal/players"
	"github.com/GameplanePanel/gameplane/agent/internal/usage"
)

// Rcon is the interface to the game's remote console.
type Rcon interface {
	Exec(cmd string) (string, error)
}

// UsageReader yields the agent's own resource consumption. It never
// errors; unknown values are flagged on the Sample so they can be
// reported as null.
type UsageReader interface {
	Read() usage.Sample
}

// Config holds the configuration for the heartbeat process.
type Config struct {
	ServerName   string
	PodUID       string
	Namespace    string
	Template     string
	Game         string
	Version      string
	Interval     time.Duration
	RCON         Rcon
	RCONProtocol string
	Usage        UsageReader
	PlayerList   *caps.PlayerList
	PlayerListRE *regexp.Regexp
	// PlayerQuery, when set, replaces the console player list as the
	// source of player counts. QueryHost is where it is sent (loopback in
	// the pod); empty means 127.0.0.1.
	PlayerQuery *caps.PlayerQuery
	QueryHost   string
	Metrics     *metrics.Metrics
}

var gvr = schema.GroupVersionResource{
	Group:    "gameplane.local",
	Version:  "v1alpha1",
	Resource: "gameservers",
}

// Run loops until ctx is cancelled. If anything in the setup fails
// (e.g. no in-cluster config available because we're in a dev env),
// it logs and returns gracefully — the server can still serve other
// endpoints without heartbeats.
func Run(ctx context.Context, cfg Config) {
	if cfg.ServerName == "" {
		slog.Info("heartbeat disabled: no GAMEPLANE_SERVER_NAME")
		return
	}
	if cfg.Namespace == "" {
		cfg.Namespace = readNamespace()
	}
	if cfg.Namespace == "" {
		slog.Info("heartbeat disabled: no namespace available")
		return
	}
	if cfg.Interval == 0 {
		cfg.Interval = 20 * time.Second
	}

	restCfg, err := rest.InClusterConfig()
	if err != nil {
		slog.Warn("heartbeat disabled: not in-cluster", "err", err)
		return
	}
	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		slog.Error("heartbeat dynamic client", "err", err)
		return
	}

	// Compile the player list regex if configured. CompileEntryRegex puts
	// the pattern in multiline mode so ^/$ anchor per line, matching the
	// players endpoint's parsing of the same declared regex.
	if cfg.PlayerList != nil && cfg.PlayerList.EntryRegex != "" {
		re, err := players.CompileEntryRegex(cfg.PlayerList.EntryRegex)
		switch {
		case err != nil:
			slog.Warn("invalid player list entryRegex in heartbeat; using default parser", "err", err)
		default:
			cfg.PlayerListRE = re
		}
	}

	t := time.NewTicker(cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := sendOnce(ctx, dyn, cfg); err != nil {
				slog.Warn("heartbeat", "err", err)
			}
		}
	}
}

func sendOnce(ctx context.Context, dyn dynamic.Interface, cfg Config) error {
	observedAt := metav1.Now().UTC().Format(time.RFC3339)
	agent := map[string]any{
		"lastHeartbeat": observedAt,
		"playerQuery":   nil,
		"version":       cfg.Version,
		// gameVersion: the agent has no source for the game's actual
		// running version. cfg.Game is the template's game identifier
		// (e.g. "minecraft-java", "palworld"), not a version string, and
		// must not be reported as one (spec 018 F-105). Patch null so a
		// merge patch clears any stale value from before this fix, same
		// as the unknown-is-null contract used below for players/usage.
		"gameVersion": nil,
	}

	// Prepare the metrics snapshot. Will be updated below as we gather data.
	var metricsSnap metrics.Snapshot
	if cfg.Metrics != nil {
		metricsSnap.ServerName = cfg.ServerName
		metricsSnap.Namespace = cfg.Namespace
		metricsSnap.TemplateName = cfg.Template
		metricsSnap.GameName = cfg.Game
	}

	// playersOnline/playersMax are null ("unknown") unless the game actually
	// answered a player-count query. A failing "list" is common on startup
	// and for games without RCON; emitting a sentinel like -1 here is wrong
	// because the dashboard sums playersOnline across servers (-1 + -1 =
	// -2). null/absent is the contract for "unknown" — a JSON merge patch
	// with null clears any prior value. playersMax stays null when the game
	// reports an online count but no maximum, so the dashboard shows "—"
	// rather than a bogus cap of 0.
	if online, maxN, qualified, err := queryPlayerCounts(ctx, cfg); err == nil {
		agent["playersOnline"] = online
		if cfg.PodUID != "" && qualified {
			agent["playerQuery"] = map[string]string{"podUID": cfg.PodUID, "observedAt": observedAt}
		}
		// Status patch: playersMax is only emitted when maxN > 0 (a real
		// finite limit). Unknown (maxN=0) and unlimited (maxN=-1) both patch
		// to null, since -1 is an internal metric-only sentinel and the
		// dashboard must distinguish "unknown" from "no limit".
		agent["playersMax"] = nullable(int64(maxN), maxN > 0)
		// Update metrics with player counts. maxN is emitted when known: -1 for
		// unlimited, positive for a finite limit. Absent (PlayersMaxKnown=false)
		// when unknown (maxN=0).
		if cfg.Metrics != nil {
			metricsSnap.PlayersOnline = online
			metricsSnap.PlayersOnlineKnown = true
			metricsSnap.PlayersMax = maxN
			metricsSnap.PlayersMaxKnown = (maxN != 0)
		}
	} else {
		agent["playersOnline"] = nil
		agent["playersMax"] = nil
	}
	// Resource usage follows the same null-on-unknown contract: an
	// unreadable source patches null so the dashboard renders "—" rather
	// than a frozen value. The keys are always present so a merge patch
	// clears a prior reading once a source goes away.
	if cfg.Usage != nil {
		s := cfg.Usage.Read()
		agent["cpuMillicores"] = nullable(s.CPUMillicores, s.CPUKnown)
		agent["cpuLimitMillicores"] = nullable(s.CPULimitMillicores, s.CPULimitKnown)
		agent["memoryBytes"] = nullable(s.MemoryBytes, s.MemoryKnown)
		agent["memoryLimitBytes"] = nullable(s.MemoryLimitBytes, s.MemoryLimitKnown)
		agent["diskUsedBytes"] = nullable(s.DiskUsedBytes, s.DiskKnown)
		agent["diskTotalBytes"] = nullable(s.DiskTotalBytes, s.DiskTotalKnown)
		// Update metrics with usage data.
		if cfg.Metrics != nil {
			metricsSnap.CPUMillicores = s.CPUMillicores
			metricsSnap.CPUKnown = s.CPUKnown
			metricsSnap.CPULimitMillicores = s.CPULimitMillicores
			metricsSnap.CPULimitKnown = s.CPULimitKnown
			metricsSnap.MemoryBytes = s.MemoryBytes
			metricsSnap.MemoryKnown = s.MemoryKnown
			metricsSnap.MemoryLimitBytes = s.MemoryLimitBytes
			metricsSnap.MemoryLimitKnown = s.MemoryLimitKnown
			metricsSnap.DiskUsedBytes = s.DiskUsedBytes
			metricsSnap.DiskKnown = s.DiskKnown
			metricsSnap.DiskTotalKnown = s.DiskTotalKnown
			metricsSnap.DiskTotalBytes = s.DiskTotalBytes
		}
	}

	// Emit the metrics snapshot.
	if cfg.Metrics != nil {
		cfg.Metrics.Update(metricsSnap)
	}

	patch := map[string]any{
		"status": map[string]any{"agent": agent},
	}
	body, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	_, err = dyn.Resource(gvr).
		Namespace(cfg.Namespace).
		Patch(ctx, cfg.ServerName, types.MergePatchType, body, metav1.PatchOptions{}, "status")
	return err
}

// nullable returns v when known, else nil, so a JSON merge patch with a
// null clears any stale value the dashboard would otherwise show forever.
func nullable(v int64, known bool) any {
	if !known {
		return nil
	}
	return v
}

// queryPlayerCounts issues an RCON command and derives the online count
// and, when the response is in a recognized Minecraft format, the configured
// maximum (maxPlayers is 0 when no maximum is reported). The command and optional
// regex come from cfg.PlayerList; defaults to "list" with a loose parse.
// When EntryRegex is configured, the online count is the number of regex
// matches. err is non-nil only when RCON fails or no online count can be
// parsed at all.
func queryPlayerCounts(ctx context.Context, cfg Config) (online, maxPlayers int, qualified bool, err error) {
	if cfg.PlayerQuery != nil {
		online, maxPlayers, err = queryPlayerCountsA2S(ctx, cfg)
		return online, maxPlayers, err == nil, err
	}
	cmd := "list"
	if cfg.PlayerList != nil && cfg.PlayerList.Command != "" {
		cmd = cfg.PlayerList.Command
	}
	raw, err := cfg.RCON.Exec(cmd)
	if err != nil {
		return 0, 0, false, err
	}
	// Preserve legacy dashboard counts even for loose parses. A number in
	// a loading message or zero matches in an error reply cannot qualify
	// startup. An empty JSON list is the normal empty Rust/Palworld reply.
	qualified = cfg.PlayerList != nil && cfg.PlayerList.Command != "" &&
		(cfg.PlayerList.EntryRegex == "" || cfg.PlayerListRE != nil)

	// If a custom regex is configured, count matches for online and set maxPlayers to -1.
	if cfg.PlayerListRE != nil {
		online = players.CountWithRegex(raw, cfg.PlayerListRE)
		return online, -1, qualified && (online > 0 || emptyPlayerList(raw, cfg.RCONProtocol, cmd)), nil
	}

	// Default behavior: use ParseCounts for Minecraft, loose first-number parse for online.
	_, m, knownCounts := players.ParseCounts(raw)
	// A maximum the status cannot hold is reported as unknown.
	if knownCounts && m <= math.MaxInt32 {
		maxPlayers = m
	}
	// Very loose parse for online — we only care about the first number.
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			continue
		}
		n := 0
		for i < len(raw) && raw[i] >= '0' && raw[i] <= '9' {
			n = n*10 + int(raw[i]-'0')
			// The status fields are int32. The API server refuses the whole
			// patch, heartbeat included, for one larger count, so such a
			// number is an unknown count.
			if n > math.MaxInt32 {
				return 0, 0, false, errors.New("player count out of range")
			}
			i++
		}
		return n, maxPlayers, qualified && (knownCounts || playerCountReply.MatchString(strings.TrimSpace(raw))), nil
	}
	return 0, maxPlayers, false, fmt.Errorf("no player count in %q", raw)
}

var playerCountReply = regexp.MustCompile(`(?i)^(?:there are )?[0-9]+(?: players?(?: online| connected)?)?[.:]?$`)

func emptyPlayerList(raw, protocol, command string) bool {
	trimmed := strings.TrimSpace(raw)
	if protocol == "battleye" && command == "players" {
		// BattlEye lists a row per connected player followed by its total.
		// Only a complete table with the native empty footer confirms zero.
		return strings.Contains(trimmed, "[#] [IP Address]:[Port] [Ping] [GUID] [Name]") && strings.HasSuffix(trimmed, "\n(0 players in total)")
	}
	var entries []json.RawMessage
	if strings.HasPrefix(trimmed, "[") {
		return json.Unmarshal([]byte(trimmed), &entries) == nil && len(entries) == 0
	}
	if strings.HasPrefix(trimmed, "{") {
		var list struct{ Players []json.RawMessage }
		return json.Unmarshal([]byte(trimmed), &list) == nil && list.Players != nil && len(list.Players) == 0
	}
	return false
}

// a2sTimeout bounds one player-count query, well inside the heartbeat
// interval.
const a2sTimeout = 2 * time.Second

// queryPlayerCountsA2S reads the player count over the declared query
// protocol. Bots don't count as players, so a server with only bots on it
// reports 0 and can sleep. A server limit of 0 is reported as unknown.
func queryPlayerCountsA2S(ctx context.Context, cfg Config) (online, maxPlayers int, err error) {
	if cfg.PlayerQuery.Protocol != "a2s" {
		return 0, 0, fmt.Errorf("unsupported player query protocol %q", cfg.PlayerQuery.Protocol)
	}
	host := cfg.QueryHost
	if host == "" {
		host = "127.0.0.1"
	}
	info, err := a2s.QueryInfo(ctx, net.JoinHostPort(host, strconv.Itoa(cfg.PlayerQuery.Port)), a2sTimeout)
	if err != nil {
		return 0, 0, fmt.Errorf("player query: %w", err)
	}
	return info.Humans(), info.MaxPlayers, nil
}

// readNamespace reads the SA-projected namespace file written into
// every pod.
func readNamespace() string {
	b, err := os.ReadFile("/var/run/secrets/kubernetes.io/serviceaccount/namespace")
	if err != nil {
		return ""
	}
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return string(b)
}
