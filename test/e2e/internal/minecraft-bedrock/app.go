// Package main joins a Minecraft: Bedrock Edition server as a real client
// (JOINED depth). Current servers use NetherNet: the client asks TCP 19132 how
// to join over HTTP, then plays over UDP on the address the server returns.
//
// gophertunnel speaks one protocol version, so its version in go.mod and the
// server VERSION in the e2e test must be moved together.
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
	"github.com/sandertv/gophertunnel/minecraft"
)

func main() {
	probecli.Main(time.Minute, join)
}

// join logs in without an Xbox account and waits until the player has spawned.
func join(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
	conn, err := minecraft.Dialer{}.DialContext(ctx, "nethernet", "http://"+addr)
	if err != nil {
		return -1, "", fmt.Errorf("log in: %w", err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			log.Printf("close connection: %v", err)
		}
	}()
	if err := conn.DoSpawnContext(ctx); err != nil {
		return -1, "", fmt.Errorf("spawn: %w", err)
	}
	game := conn.GameData()
	return joindepth.JOINED, fmt.Sprintf("spawned in world %q as entity %d", game.WorldName, game.EntityRuntimeID), nil
}
