package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/gameproto"
	"github.com/GameplanePanel/gameplane/sentinel/internal/readiness"
)

// Config holds the sentinel's parsed configuration.
type Config struct {
	GameServerName      string
	GameServerNamespace string
	Ports               []PortConfig

	// WakeDeadline bounds how long a held connection waits for the real
	// game pod to come up before it is bounced/closed. Must stay below a
	// game client's own connection timeout (Minecraft/Terraria are both
	// around 30s) or the client gives up first and never sees the bounce.
	WakeDeadline time.Duration

	// UDPThreshold/UDPWindow configure the "N packets from one source in a
	// window" heuristic used to decide when a UDP port has a real player
	// (UDP has no handshake to classify or connection to hold).
	UDPThreshold int
	UDPWindow    time.Duration

	// UDPMaxSources bounds the UDP per-source tracking map so an
	// unauthenticated port scan can't grow it without bound.
	UDPMaxSources int

	// MaxConnections bounds concurrent in-flight TCP connection handler
	// goroutines across all TCP listeners, so a port scan can't spawn an
	// unbounded number of goroutines.
	MaxConnections int

	// WakePatchInterval is the minimum spacing between wake-annotation
	// patches, coalescing a burst of connecting clients into one apiserver
	// call.
	WakePatchInterval time.Duration

	// ShutdownDrainTimeout bounds how long in-flight sessions (a held or
	// handed-through player connection) are kept alive once the sentinel
	// is told to shut down. Listeners stop accepting immediately; sessions
	// already established get up to this long to finish on their own
	// before they are force-closed. Zero means close them immediately.
	ShutdownDrainTimeout time.Duration

	// upstreamAddrOverride, when non-empty, replaces the game-direct
	// Service address for every port. It is never set from the
	// environment: it exists only so tests can point run() at a loopback
	// listener standing in for the game pod.
	upstreamAddrOverride string

	// Production uses a Linux abstract socket local to the Pod's network namespace.
	readinessAddress string
}

// loadConfig reads and validates the sentinel's configuration via getenv
// (os.Getenv in production; a stub map in tests).
func loadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		readinessAddress:  readiness.Address,
		WakeDeadline:      25 * time.Second,
		UDPThreshold:      3,
		UDPWindow:         10 * time.Second,
		UDPMaxSources:     4096,
		MaxConnections:    256,
		WakePatchInterval: 2 * time.Second,

		ShutdownDrainTimeout: defaultShutdownDrainTimeout,
	}

	cfg.GameServerName = getenv("GAMESERVER_NAME")
	cfg.GameServerNamespace = getenv("GAMESERVER_NAMESPACE")
	if cfg.GameServerName == "" || cfg.GameServerNamespace == "" {
		return Config{}, errors.New("GAMESERVER_NAME and GAMESERVER_NAMESPACE are required")
	}

	ports, err := parsePortsConfig(getenv("PORTS_CONFIG"))
	if err != nil {
		return Config{}, fmt.Errorf("invalid PORTS_CONFIG: %w", err)
	}
	cfg.Ports = ports

	if v := getenv("WAKE_DEADLINE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WAKE_DEADLINE: %w", err)
		}
		cfg.WakeDeadline = d
	}
	if v := getenv("UDP_PACKET_THRESHOLD"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid UDP_PACKET_THRESHOLD: %q", v)
		}
		cfg.UDPThreshold = n
	}
	if v := getenv("UDP_PACKET_WINDOW"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid UDP_PACKET_WINDOW: %w", err)
		}
		cfg.UDPWindow = d
	}
	if v := getenv("UDP_MAX_SOURCES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid UDP_MAX_SOURCES: %q", v)
		}
		cfg.UDPMaxSources = n
	}
	if v := getenv("MAX_CONNECTIONS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return Config{}, fmt.Errorf("invalid MAX_CONNECTIONS: %q", v)
		}
		cfg.MaxConnections = n
	}
	if v := getenv("WAKE_PATCH_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return Config{}, fmt.Errorf("invalid WAKE_PATCH_INTERVAL: %w", err)
		}
		cfg.WakePatchInterval = d
	}
	if v := getenv("SHUTDOWN_DRAIN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return Config{}, fmt.Errorf("invalid SHUTDOWN_DRAIN_TIMEOUT: %q", v)
		}
		cfg.ShutdownDrainTimeout = d
	}

	return cfg, nil
}

// PortConfig holds one advertised port's parsed configuration.
type PortConfig struct {
	ContainerPort int
	Protocol      string // "TCP" or "UDP"
	WakeProtocol  string // "minecraft", "terraria", "generic", or "none"
}

// parsePortsConfig parses the PORTS_CONFIG env var.
// Format: "port:protocol:wakeProtocol,..." e.g. "25565:TCP:minecraft,19133:UDP:generic".
// Leading, trailing, and doubled commas are tolerated and ignored.
// Validates wakeProtocol names against the registry at startup.
func parsePortsConfig(config string) ([]PortConfig, error) {
	config = strings.Trim(config, ",")
	if config == "" {
		return nil, nil
	}

	var ports []PortConfig
	for _, part := range strings.Split(config, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		fields := strings.Split(part, ":")
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid port config: %q", part)
		}

		port, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil {
			return nil, fmt.Errorf("invalid port number in %q: %w", part, err)
		}

		protocol := strings.TrimSpace(strings.ToUpper(fields[1]))
		if protocol != "TCP" && protocol != "UDP" {
			return nil, fmt.Errorf("invalid protocol in %q: %q", part, fields[1])
		}

		wakeProto := strings.TrimSpace(strings.ToLower(fields[2]))
		// Validate wakeProtocol: "generic" and "none" are special cases (handled outside registry).
		// All others must be registered in the gameproto registry.
		if wakeProto != "generic" && wakeProto != "none" {
			if _, ok := gameproto.Lookup(wakeProto); !ok {
				available := gameproto.ListRegistered()
				return nil, fmt.Errorf("unknown wakeProtocol %q in %q (registered protocols: %v)", fields[2], part, available)
			}
		}

		ports = append(ports, PortConfig{
			ContainerPort: port,
			Protocol:      protocol,
			WakeProtocol:  wakeProto,
		})
	}

	return ports, nil
}

// wantsListener reports whether the sentinel should bind a listener for
// this port at all. wakeProtocol "none" means the operator still advertises
// the port (so it shows up in the Service/container spec) but nothing on it
// should ever wake the server, so the sentinel doesn't listen on it.
func wantsListener(p PortConfig) bool {
	return p.WakeProtocol != "none"
}

// gameDirectAddr is the dial target for the real game pod once it's up.
func gameDirectAddr(cfg Config, port PortConfig) string {
	if cfg.upstreamAddrOverride != "" {
		return cfg.upstreamAddrOverride
	}
	return fmt.Sprintf("%s-game-direct.%s.svc.cluster.local:%d", cfg.GameServerName, cfg.GameServerNamespace, port.ContainerPort)
}
