//go:build e2e

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// left4Dead2Command starts the server that is baked into the image, without
// the image's update on every start. sv_lan 1 lets the bot in without a Steam
// account.
var left4Dead2Command = []any{"bash", "-c",
	"cd l4d2 && exec ./srcds_run -game left4dead2 +sv_lan 1 +map c1m1_hotel"}

// TestGameServer_Left4Dead2Bot_Joined boots a Left 4 Dead 2 dedicated server
// and joins it as a player: the bot logs in and receives the map and player
// slots, which the server only sends to a connected client.
//
// L4D2 is in the HEAVY game set due to its image size (about 10 GB).
// This test DELIBERATELY NEVER RUNS IN CI. It is validated only by maintainer hand-run:
//
//	GAMEPLANE_E2E_REUSE_CLUSTER=1 GAMEPLANE_E2E_CONTEXT=<context> GAMEPLANE_E2E_GAME_BOT=1 GAMEPLANE_E2E_GAMES=left-4-dead-2 make test-e2e-keep
func TestGameServer_Left4Dead2Bot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "left-4-dead-2")
	t.Parallel()

	runGameBotTest(t, gameBotSpec{
		Game:        "left-4-dead-2",
		Template:    fmt.Sprintf("e2e-l4d2-bot-%d", time.Now().UnixNano()),
		DisplayName: "E2E Left 4 Dead 2",
		Image:       "left4devops/l4d2:latest@sha256:66af49bae4f6a615393001078330196f565e9c8bd1d0eacdaf73cd923b3572c3",
		Command:     left4Dead2Command,
		Ports: []gamePort{
			{Name: "game", Port: 27015, Protocol: "UDP"},
			{Name: "rcon", Port: 27015, Protocol: "TCP"},
		},
		StorageSize: "15Gi",
		MountPath:   "/home/steam/l4d2-dedicated",
		Resources: gameResources{
			ReqCPU: "1", ReqMem: "1Gi",
			LimCPU: "2", LimMem: "2Gi",
		},
		ReadyTimeout:  10 * time.Minute,
		ProbePort:     27015,
		ProbeDeadline: 4 * time.Minute,
		ExpectDepth:   joindepth.JOINED,
		RCON: map[string]any{
			"protocol": "source",
			"port":     int64(27015),
		},
	})
}
