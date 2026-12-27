//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// TestGameServer_VintageStoryBot_Joined boots the Vintage Story image the
// shipped module uses and joins it as a player until the server sends terrain.
// The client takes the version from the server, so a new image needs no change
// here. Not parallel: it is one of the real-game boots.
func TestGameServer_VintageStoryBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "vintage-story")

	runGameBotTest(t, gameBotSpec{
		Game:        "vintage-story",
		Template:    "e2e-vintage-story-join",
		DisplayName: "E2E Vintage Story Join",
		Image:       "ralnoc/vintagestory:1.22.8@sha256:566b6ea8c5204adb6ebc1e510ca16f4ca33658b0469ca0919c34cfc077e9037b",
		Env: map[string]string{
			"FORCE_REGENERATE_CONFIG":  "true",
			"VS_CFG_SERVER_NAME":       "Gameplane E2E",
			"VS_CFG_ENFORCE_WHITELIST": "false",
		},
		// CI has no game account. The image has no setting for the account
		// check, so turn it off in the file its settings are built from. The
		// grep fails the start if the image ever renames that line.
		Command: []any{"/bin/sh", "-c", `set -e
sed -i 's/^VerifyPlayerAuth: true/VerifyPlayerAuth: false/' server-config.yaml
grep -q '^VerifyPlayerAuth: false' server-config.yaml
exec ./entrypoint.sh`},
		Ports: []gamePort{
			{Name: "game", Port: 42420, Protocol: "TCP"},
			{Name: "game-udp", Port: 42420, Protocol: "UDP"},
		},
		StorageSize: "3Gi",
		MountPath:   "/vintagestory/data",
		Resources: gameResources{
			ReqCPU: "500m",
			ReqMem: "1536Mi",
			LimCPU: "2",
			LimMem: "3Gi",
		},
		ReadyTimeout:     15 * time.Minute,
		ProbePort:        42420,
		ProbeDeadline:    4 * time.Minute,
		NegativeDeadline: 15 * time.Second,
		ExpectDepth:      joindepth.JOINED,
		RCON:             map[string]any{"protocol": "none"},
		// Ready once the server LISTENs on 42420 (0xA5B4), as in the module.
		Probes: map[string]any{
			"readiness": map[string]any{
				"exec":                map[string]any{"command": []any{"sh", "-c", "grep -qsE ':A5B4 [0-9A-F]+:[0-9A-F]{4} 0A' /proc/net/tcp /proc/net/tcp6"}},
				"initialDelaySeconds": int64(20),
				"periodSeconds":       int64(10),
				"timeoutSeconds":      int64(5),
				"failureThreshold":    int64(90),
			},
		},
	})
}
