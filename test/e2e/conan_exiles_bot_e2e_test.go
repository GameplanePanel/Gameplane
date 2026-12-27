//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// TestGameServer_ConanExilesBot_Query boots a real Conan Exiles server, reads its
// Steam query answer, and lists the players over RCON through Gameplane.
//
// Heavy: about 9 GB of memory and a 5 GB SteamCMD download. It never runs in CI
// (see buckets.sh); run it by hand with GAMEPLANE_E2E_GAMES=conan-exiles.
func TestGameServer_ConanExilesBot_Query(t *testing.T) {
	skipUnlessGameInScope(t, "conan-exiles")

	const listPlayers = "listplayers"
	runGameBotTest(t, gameBotSpec{
		Game:        "conan-exiles",
		Template:    "e2e-conan-exiles",
		DisplayName: "E2E Conan Exiles",
		Image:       "ipshosting/conan:2026.12.19@sha256:3903b05b71f28b12425e5660483a11d568d2d46d996fdd44c5a0e69332affd3c",
		Env: map[string]string{
			"NAME":        "Gameplane E2E",
			"MAX_PLAYERS": "10",
		},
		Ports: []gamePort{
			{Name: "game", Port: 7777, Protocol: "UDP"},
			{Name: "raw", Port: 7778, Protocol: "UDP"},
			{Name: "query", Port: 27015, Protocol: "UDP"},
			{Name: "rcon", Port: 25575, Protocol: "TCP"},
		},
		StorageSize: "40Gi",
		MountPath:   "/home/container",
		Resources: gameResources{
			ReqCPU: "2",
			ReqMem: "10Gi",
			LimCPU: "4",
			LimMem: "14Gi",
		},
		ReadyTimeout:     30 * time.Minute,
		ProbePort:        27015,
		ProbeDeadline:    4 * time.Minute,
		NegativeDeadline: 15 * time.Second,
		ExpectDepth:      joindepth.QUERY,
		RCON:             map[string]any{"protocol": "source", "port": int64(25575), "passwordEnv": "RCON_PASSWORD"},
		Actions: []any{
			map[string]any{"id": "list-players", "displayName": "List players", "command": listPlayers},
		},
		// The reply always starts with the table header, also with nobody online.
		Control: pathAControl{Mode: "console", Action: "list-players", ConsoleCommand: listPlayers, ExpectRaw: "Char name"},
	})
}
