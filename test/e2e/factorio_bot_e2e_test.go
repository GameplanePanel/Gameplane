//go:build e2e

package e2e

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// factorioCommand starts from the image's example settings, without account
// checks and without a public listing: the client has no factorio.com account.
const factorioCommand = `set -eu
mkdir -p /factorio/config
sed -e 's/"require_user_verification": true/"require_user_verification": false/' \
    -e 's/"public": true/"public": false/' \
    /opt/factorio/data/server-settings.example.json > /factorio/config/server-settings.json
exec /docker-entrypoint.sh`

// TestGameServer_FactorioBot_Joined boots a Factorio server through the operator,
// waits for it to reach Running, then joins it with a client that logs in and
// downloads the map.
//
// A server only accepts a client of exactly its own version, so move the image
// and the release in internal/factorio/app.go together.
//
// Deliberately NOT t.Parallel(): two real game servers booting concurrently
// OOM-starves a single kind node.
func TestGameServer_FactorioBot_Joined(t *testing.T) {
	skipUnlessGameInScope(t, "factorio")

	runGameBotTest(t, gameBotSpec{
		Game:        "factorio",
		Template:    "e2e-factorio",
		DisplayName: "E2E Factorio",
		// The module's pinned stable version.
		Image: "factoriotools/factorio:stable-2.1.25@sha256:edf9f40a4b5fbd549a577448ad4fc9f44a0b0c01087bfd090a327ab9e8b08384",
		Env: map[string]string{
			"LOAD_LATEST_SAVE": "true",
		},
		Command: []any{"bash", "-c", factorioCommand},
		Ports: []gamePort{
			{Name: "game", Port: 34197, Protocol: "UDP"},
			{Name: "rcon", Port: 27015, Protocol: "TCP"},
		},
		StorageSize: "1Gi",
		MountPath:   "/factorio",
		Resources: gameResources{
			ReqCPU: "250m",
			ReqMem: "512Mi",
			LimCPU: "1",
			LimMem: "2Gi",
		},
		ReadyTimeout:  8 * time.Minute,
		ProbePort:     34197,
		ProbeDeadline: 4 * time.Minute,
		ExpectDepth:   joindepth.JOINED,
		RCON: map[string]any{
			"protocol":     "source",
			"port":         int64(27015),
			"passwordFile": "config/rconpw",
		},
		ConsoleMode: "pty",
		Probes: map[string]any{
			"readiness": map[string]any{
				"tcpSocket":           map[string]any{"port": "rcon"},
				"initialDelaySeconds": int64(10),
				"periodSeconds":       int64(10),
				"failureThreshold":    int64(30),
			},
		},
	})
}
