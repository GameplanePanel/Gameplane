//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// teamFortress2Command starts the image's own script with sv_lan 1, which lets
// the bot in without a Steam account. The image has no setting for it.
var teamFortress2Command = []any{"bash", "-c",
	`sed -i "s/+map /+sv_lan 1 +map /" entry.sh && exec bash entry.sh`}

// TestGameServer_TeamFortress2Bot_Joined boots a Team Fortress 2 dedicated server
// and joins it as a player: the bot logs in and receives the map and player
// slots, which the server only sends to a connected client.
//
// TF2 is in the HEAVY game set due to SteamCMD server download footprint.
// This test DELIBERATELY NEVER RUNS IN CI. It is validated only by maintainer hand-run:
//
//	GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=team-fortress-2 make test-e2e-keep
func TestGameServer_TeamFortress2Bot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "team-fortress-2")
	t.Parallel()

	runGameBotTest(t, gameBotSpec{
		Game:        "team-fortress-2",
		Template:    fmt.Sprintf("e2e-tf2-bot-%d", time.Now().UnixNano()),
		DisplayName: "E2E Team Fortress 2",
		Image:       "cm2network/tf2:latest@sha256:39c03ecbee022350a13aec49c7948263c00b5a0d5874b72faf0f4193de863e7b",
		Env: map[string]string{
			"SRCDS_STARTMAP": "ctf_2fort",
			// The image sets the password "changeme" when this is missing.
			"SRCDS_PW": "",
		},
		Command: teamFortress2Command,
		Ports: []gamePort{
			{Name: "game", Port: 27015, Protocol: "UDP"},
			{Name: "rcon", Port: 27015, Protocol: "TCP"},
		},
		StorageSize: "20Gi",
		MountPath:   "/home/steam/tf-dedicated",
		Resources: gameResources{
			ReqCPU: "1", ReqMem: "1Gi",
			LimCPU: "2", LimMem: "2Gi",
		},
		ReadyTimeout: 10 * time.Minute,
		ProbePort:    27015,
		// Without probes the server counts as Running once its container starts, so
		// the bot's deadline has to cover the download of the game (14 GB).
		ProbeDeadline:    30 * time.Minute,
		NegativeDeadline: time.Minute,
		ExpectDepth:      joindepth.JOINED,
		RCON: map[string]any{
			"protocol": "source",
			"port":     int64(27015),
		},
	})
}
