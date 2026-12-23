//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// TestGameServer_MinecraftBedrockBot_Joined boots a real Bedrock server and joins
// it with a real client, which proves the TCP handshake port and the UDP gameplay
// port both work through Gameplane. It then sends a command through the console.
//
// VERSION and gophertunnel in go.mod speak one protocol version: move them
// together. Not parallel: it is one of the real-game boots.
func TestGameServer_MinecraftBedrockBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "minecraft-bedrock")

	runGameBotTest(t, gameBotSpec{
		Game:        "minecraft-bedrock",
		Template:    "e2e-bedrock",
		DisplayName: "E2E Minecraft Bedrock",
		Image:       "itzg/minecraft-bedrock-server:2026.12.2@sha256:d69fe0e4e1af551fcf3191800d35e4417002e89c5c69da07a03ead9585f58ed3",
		Env: map[string]string{
			"EULA":             "TRUE",
			"VERSION":          "1.26.71.1",
			"ONLINE_MODE":      "false", // CI has no Xbox account
			"ALLOW_LIST":       "false",
			"SERVER_UDP_PORTS": "19132",
			"LEVEL_TYPE":       "FLAT",
			"VIEW_DISTANCE":    "5",
		},
		Ports: []gamePort{
			{Name: "game", Port: 19132, Protocol: "TCP"},
			{Name: "game-udp", Port: 19132, Protocol: "UDP"},
		},
		StorageSize: "2Gi",
		MountPath:   "/data",
		Resources: gameResources{
			ReqCPU: "250m",
			ReqMem: "512Mi",
			LimCPU: "2",
			LimMem: "1536Mi",
		},
		ReadyTimeout:     10 * time.Minute,
		ProbePort:        19132,
		ProbeDeadline:    4 * time.Minute,
		NegativeDeadline: 15 * time.Second,
		ExpectDepth:      joindepth.JOINED,
		Probes: map[string]any{
			"readiness": map[string]any{
				"exec":                map[string]any{"command": []any{"mc-monitor", "status-bedrock", "--host", "127.0.0.1", "--port", "19132"}},
				"initialDelaySeconds": int64(10),
				"periodSeconds":       int64(10),
				"timeoutSeconds":      int64(5),
				"failureThreshold":    int64(90),
			},
		},
		RCON:        map[string]any{"protocol": "none"},
		ConsoleMode: "pty",
		Actions: []any{
			map[string]any{
				"id":          "broadcast",
				"displayName": "Broadcast message",
				"transport":   "stdin",
				"command":     "say {{.Params.message}}",
				"params": []any{
					map[string]any{"name": "message", "type": "string", "required": true},
				},
			},
		},
		Control: pathAControl{Mode: "stdin", Action: "broadcast"},
	})
}
