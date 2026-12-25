//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// sevenDaysCommand turns EasyAntiCheat off and allows the Local platform, which
// a client without a Steam account logs in with. The image only fills in a
// missing LinuxGSM config, so ours stays.
const sevenDaysCommand = `set -eu
dir=/home/sdtdserver/lgsm/config-lgsm/sdtdserver
mkdir -p "$dir"
cat > "$dir/sdtdserver.cfg" <<'CFG'
startparameters="-quit -batchmode -nographics -dedicated -configfile=${servercfgfullpath} -EACEnabled=false -ServerAllowCrossplay=false -crossplatform=None -serverplatforms=Steam,LAN,Local, -ServerVisibility=0"
CFG
exec /home/sdtdserver/user.sh`

// TestGameServer_SevenDaysToDieBot_Joined boots a REAL 7 Days to Die server
// (vinanrra/7dtd-server) through the operator, waits for it to reach Running,
// then joins it with a client that logs in and spawns a player.
//
// It is in the heavy set: the server downloads about 17 GB through SteamCMD on
// its first boot. It never runs in CI, only on a maintainer hand-run with
// GAMEPLANE_E2E_GAMES=all or =7-days-to-die.
//
// The test is deliberately NOT t.Parallel(): concurrent real-game boots OOM-starve
// a single kind node.
func TestGameServer_SevenDaysToDieBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "7-days-to-die")

	runGameBotTest(t, gameBotSpec{
		Game:        "7-days-to-die",
		Template:    "e2e-7-days-to-die",
		DisplayName: "E2E 7 Days to Die",
		// Pinned to a specific version tag rather than floating :latest.
		Image: "vinanrra/7dtd-server:v0.10.0@sha256:dfd94fe7abd234c6ff42596fec3ff55b0e5fdb66b62c66a2275fce5cbd576efe",
		Env: map[string]string{
			// Required by LinuxGSM: START_MODE=1 means "start server" (vs. 0/2/4 which install/update/backup then exit).
			"START_MODE": "1",
			// The game version, as a Steam branch. The client was checked against it.
			"VERSION": "v3.5.0",
		},
		Command: []any{"bash", "-c", sevenDaysCommand},
		Ports: []gamePort{
			{Name: "game", Port: 26900, Protocol: "TCP"},
			{Name: "game-udp", Port: 26900, Protocol: "UDP"},
			{Name: "game2", Port: 26901, Protocol: "UDP"},
			{Name: "game3", Port: 26902, Protocol: "UDP"},
			{Name: "telnet", Port: 8081, Protocol: "TCP"},
		},
		// The world saves. The game install stays in the container's own layer.
		StorageSize: "10Gi",
		MountPath:   "/home/sdtdserver/.local/share/7DaysToDie",
		Resources: gameResources{
			ReqCPU: "2",
			ReqMem: "6Gi",
			LimCPU: "4",
			LimMem: "12Gi",
		},
		// Without probes the server counts as Running once its container starts, so
		// the client's deadline has to cover the download and the world start.
		ReadyTimeout: 25 * time.Minute,
		// The client joins on this port + 2, where the game's UDP transport listens.
		ProbePort:        26900,
		ProbeDeadline:    30 * time.Minute,
		NegativeDeadline: time.Minute,
		ExpectDepth:      joindepth.JOINED,
		// No RCON (template sets rcon.protocol: none; telnet password cannot be wired).
		RCON: map[string]any{"protocol": "none"},
		// No probes configured; the template deliberately omits them.
		Probes: nil,
	})
}
