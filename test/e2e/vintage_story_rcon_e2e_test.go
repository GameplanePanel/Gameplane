//go:build e2e

package e2e

import (
	"net/http"
	"testing"
	"time"
)

// TestGameServer_VintageStory_RCON boots a real Vintage Story server and reads its
// player count over RCON through Gameplane. The game has no query protocol and
// its login is undocumented, so there is no join probe. The reply proves that the
// server runs, and that the RCON mod the image downloads at start still works.
func TestGameServer_VintageStory_RCON(t *testing.T) {
	skipUnlessGameInScope(t, "vintage-story")

	// The game port opens before the RCON mod starts to listen, so RCON gets
	// longer than the default. The 7 comes from VS_CFG_MAX_CLIENTS, so this
	// also proves settings apply.
	control := pathAControl{
		Mode:         "rcon",
		Action:       "server-stats",
		ExpectRaw:    "Players online: 0 / 7",
		RCONDeadline: 3 * time.Minute,
	}
	gs, ns := createGameBotServer(t, envInstance, gameBotSpec{
		Game:        "vintage-story",
		Template:    "e2e-vintage-story",
		DisplayName: "E2E Vintage Story",
		Image:       "ralnoc/vintagestory:1.22.8@sha256:566b6ea8c5204adb6ebc1e510ca16f4ca33658b0469ca0919c34cfc077e9037b",
		Env: map[string]string{
			"VS_RCON_ENABLED":                "true",
			"VS_RCON_CLIENT_CFG_SERVER_HOST": "127.0.0.1",
			"FORCE_REGENERATE_CONFIG":        "true",
			"VS_CFG_SERVER_NAME":             "Gameplane E2E",
			"VS_CFG_MAX_CLIENTS":             "7",
		},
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
		ReadyTimeout: 15 * time.Minute,
		// Ready once the server LISTENs on 42420 (0xA5B4).
		Probes: map[string]any{
			"readiness": map[string]any{
				"exec":                map[string]any{"command": []any{"sh", "-c", "grep -qsE ':A5B4 [0-9A-F]+:[0-9A-F]{4} 0A' /proc/net/tcp /proc/net/tcp6"}},
				"initialDelaySeconds": int64(20),
				"periodSeconds":       int64(10),
				"timeoutSeconds":      int64(5),
				"failureThreshold":    int64(90),
			},
		},
		RCON: map[string]any{
			"protocol":    "source",
			"port":        int64(42425),
			"passwordEnv": "VS_RCON_SERVER_CFG_PASSWORD",
		},
		Actions: []any{
			map[string]any{"id": "server-stats", "displayName": "Server stats", "command": "stats"},
		},
		Control: control,
	})
	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	cli := envInstance.APIClient(t, adminUsername, adminPassword)
	defer cli.Close()

	// A module declaration alone cannot make a command usable, even by the
	// primary administrator. Approve this server's effective implementation.
	resp, _, err := cli.Post("/servers/"+gs+"/actions/run", map[string]string{"id": control.Action})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unapproved stats returned %d, want 403", resp.StatusCode)
	}
	approveFixtureCommand(t, cli, "local", ns, gs, "e2e-vintage-story")
	if got := runControlActionRCON(t, cli, gs, ns, control); got != control.ExpectRaw {
		t.Fatal("stats reply disclosed more than the anonymous player count")
	}
}
