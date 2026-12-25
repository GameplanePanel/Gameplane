// Package main joins a Factorio server as a player (JOINED depth): the server
// accepts the login and sends its whole map, which the probe checks against
// the checksum that the server announced.
//
// A Factorio server only accepts a client of exactly its own version, so
// release and the image in the e2e test must be moved together.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/factorio/factorioproto"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
)

// release holds the values that a 2.1.25 server prints when it starts.
var release = factorioproto.Release{
	Version:           [3]byte{2, 1, 25},
	Build:             88022,
	CoreChecksum:      3872468720,
	PrototypeChecksum: 4281504388,
	Mods: []factorioproto.Mod{
		{Name: "base", Checksum: 139038227},
		{Name: "elevated-rails", Checksum: 1429039930},
		{Name: "recycler", Checksum: 3293728126},
		{Name: "quality", Checksum: 4220722184},
		{Name: "space-age", Checksum: 3286692524},
	},
}

func main() {
	probecli.Main(time.Minute, join)
}

func join(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
	// The server keeps a lost player for a while and refuses the same name.
	name := "gameplane-bot-" + rand.Text()[:6]
	world, err := factorioproto.Join(ctx, addr, name, release)
	if errors.Is(err, factorioproto.ErrDenied) {
		return joindepth.QUERY, "", err
	}
	if err != nil {
		return -1, "", err
	}
	return joindepth.JOINED, fmt.Sprintf("server %s accepted the player as peer %d and sent its %d byte map",
		release, world.PeerID, world.Size), nil
}
