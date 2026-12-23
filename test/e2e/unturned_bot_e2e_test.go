//go:build e2e

package e2e

import (
	"os"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// TestGameServer_UnturnedBot_Query boots a real Unturned server and reads its
// Steam query answer.
//
// It never runs in CI (see buckets.sh): the server only starts with a Steam Game
// Server Login Token, taken from GAMEPLANE_E2E_UNTURNED_GSLT. Run it by hand with
// GAMEPLANE_E2E_GAMES=unturned.
func TestGameServer_UnturnedBot_Query(t *testing.T) {
	skipUnlessGameInScope(t, "unturned")
	token := os.Getenv("GAMEPLANE_E2E_UNTURNED_GSLT")
	if token == "" {
		t.Skip("set GAMEPLANE_E2E_UNTURNED_GSLT to a Steam Game Server Login Token for app 304930")
	}

	runGameBotTest(t, gameBotSpec{
		Game:        "unturned",
		Template:    "e2e-unturned",
		DisplayName: "E2E Unturned",
		Image:       "ipshosting/unturned:2026.12.19@sha256:f92f6f2ed7afbf31f2b2d62aec83a50c0b9dfe012aa0334b96669d097ca2cdcb",
		Env: map[string]string{
			"NAME": "Gameplane E2E",
			"GSLT": token,
		},
		Ports: []gamePort{
			{Name: "query", Port: 27015, Protocol: "UDP"},
			{Name: "game", Port: 27016, Protocol: "UDP"},
		},
		StorageSize: "10Gi",
		MountPath:   "/home/container",
		Resources: gameResources{
			ReqCPU: "1",
			ReqMem: "2Gi",
			LimCPU: "2",
			LimMem: "4Gi",
		},
		ReadyTimeout:     15 * time.Minute,
		ProbePort:        27015,
		ProbeDeadline:    15 * time.Minute, // the server has no readiness signal of its own
		NegativeDeadline: 15 * time.Second,
		ExpectDepth:      joindepth.QUERY,
		RCON:             map[string]any{"protocol": "none"},
		ConsoleMode:      "pty",
	})
}
