// Package main joins a Vintage Story server as a player (JOINED depth).
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/vintage-story/vintageproto"
)

func main() {
	probecli.Main(time.Minute, join)
}

func join(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
	version, err := vintageproto.Join(ctx, addr, "gameplane-bot")
	if err != nil {
		return -1, "", fmt.Errorf("join: %w", err)
	}
	return joindepth.JOINED, fmt.Sprintf("terrain received from a %s server (network version %s)", version.Game, version.Network), nil
}
