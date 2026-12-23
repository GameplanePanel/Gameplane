//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// TestGameServer_CoreKeeperBot_Query installs a real Core Keeper server with
// SteamCMD, boots it and reads its Steam query answer. SERVER_PORT turns direct
// connect on; the query port is one above it. Not parallel: it is one of the
// real-game boots.
func TestGameServer_CoreKeeperBot_Query(t *testing.T) {
	skipUnlessGameInScope(t, "core-keeper")

	runGameBotTest(t, gameBotSpec{
		Game:        "core-keeper",
		Template:    "e2e-core-keeper",
		DisplayName: "E2E Core Keeper",
		Image:       "escaping/core-keeper-dedicated:v2.8.1@sha256:87fa7925596264e1460cb6c7c128e9d39ac5445206e04e587993b5d4afa7c90f",
		Env: map[string]string{
			"SERVER_PORT": "27015",
			"WORLD_NAME":  "Gameplane E2E",
			"PASSWORD":    "gameplane-e2e",
			"MAX_PLAYERS": "4",
		},
		Ports: []gamePort{
			{Name: "game", Port: 27015, Protocol: "UDP"},
			{Name: "query", Port: 27016, Protocol: "UDP"},
		},
		StorageSize: "2Gi",
		MountPath:   "/home/steam/core-keeper-data",
		Resources: gameResources{
			ReqCPU: "500m",
			ReqMem: "1536Mi",
			LimCPU: "2",
			LimMem: "3Gi",
		},
		ReadyTimeout:     15 * time.Minute,
		ProbePort:        27016,
		ProbeDeadline:    4 * time.Minute,
		NegativeDeadline: 15 * time.Second,
		ExpectDepth:      joindepth.QUERY,
		Players:          map[string]any{"query": map[string]any{"protocol": "a2s", "port": int64(27016)}},
		// 0x6988 is the query port, 27016.
		Probes: map[string]any{
			"readiness": map[string]any{
				"exec":                map[string]any{"command": []any{"sh", "-c", "grep -qsE ':6988 ' /proc/net/udp /proc/net/udp6"}},
				"initialDelaySeconds": int64(30),
				"periodSeconds":       int64(10),
				"timeoutSeconds":      int64(5),
				"failureThreshold":    int64(90),
			},
		},
		RCON:        map[string]any{"protocol": "none"},
		ConsoleMode: "none",
	})
}
