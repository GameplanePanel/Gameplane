//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// TestGameServer_TModLoaderBot_Joined boots the tModLoader server image the
// shipped module uses, then joins it with the Terraria client plus tModLoader's
// version and mod handshake until the server sends WorldData. The client takes
// the version from the server, so a new image digest needs no change here.
//
// The image is small (about 75 MB to pull), but its start script downloads the
// .NET runtime, so the test needs public egress. Not parallel: it is one of
// the real-game boots.
func TestGameServer_TModLoaderBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "tmodloader")

	runGameBotTest(t, gameBotSpec{
		Game:        "tmodloader",
		Template:    "e2e-tmodloader-join",
		DisplayName: "E2E tModLoader Join",
		Image:       "passivelemon/terraria-docker:tmodloader-latest@sha256:49ec72368b1310bc32d50a935e8af736a208419e78fd93cf1dc5366327751b84",
		Env: map[string]string{
			"WORLDNAME":  "e2e",
			"AUTOCREATE": "1", // small world
			"MAXPLAYERS": "4",
			"MODPACK":    "vanilla",
		},
		// The image exits unless MODPACK names a pack that exists, so create an
		// empty one first, as the module does.
		Command: []any{"/bin/sh", "-c", `set -e
mods=/opt/terraria/config/ModPacks/vanilla/Mods
mkdir -p "$mods"
[ -e "$mods/enabled.json" ] || echo '[]' > "$mods/enabled.json"
exec /opt/terraria/entrypoint.sh`},
		Ports: []gamePort{
			{Name: "game", Port: 7777, Protocol: "TCP"},
		},
		StorageSize: "2Gi",
		MountPath:   "/opt/terraria/config",
		Resources: gameResources{
			ReqCPU: "500m",
			ReqMem: "1Gi",
			LimCPU: "2",
			LimMem: "4Gi",
		},
		ReadyTimeout:     10 * time.Minute,
		ProbePort:        7777,
		ProbeDeadline:    4 * time.Minute,
		NegativeDeadline: 15 * time.Second,
		ExpectDepth:      joindepth.JOINED,
		RCON:             map[string]any{"protocol": "none"},
		ConsoleMode:      "pty",
		// The module's readiness probe: a tcpSocket probe's connect-and-close
		// crashes the server. 0x1E61 is port 7777, 0A is LISTEN.
		Probes: map[string]any{
			"readiness": map[string]any{
				"exec": map[string]any{
					"command": []any{"sh", "-c", "grep -qsE ':1E61 [0-9A-F]+:[0-9A-F]{4} 0A' /proc/net/tcp /proc/net/tcp6"},
				},
				"initialDelaySeconds": int64(30),
				"periodSeconds":       int64(10),
				"failureThreshold":    int64(30),
			},
		},
	})
}
