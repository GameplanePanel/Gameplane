package sourceproto

import (
	"context"
	"fmt"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/a2sproto"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

// JoinProbe returns a probe that joins a server of the given engine as a
// player (JOINED depth). The server must run with sv_lan 1, because CI has no
// Steam account.
func JoinProbe(engine Engine) func(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
	return func(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
		server, err := a2sproto.QueryInfo(ctx, addr)
		if err != nil {
			return -1, "", fmt.Errorf("query version: %w", err)
		}
		game, err := Join(ctx, engine, addr, "gameplane-bot", server.Version)
		if err != nil {
			return joindepth.QUERY, "", err
		}
		return joindepth.JOINED, fmt.Sprintf("%s server %s connected the player and sent map %q with %d slots",
			game.GameDir, server.Version, game.Map, game.MaxPlayers), nil
	}
}
