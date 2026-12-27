// Package main joins a Garry's Mod server as a player (JOINED depth).
package main

import (
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/sourceproto"
)

func main() {
	probecli.Main(30*time.Second, sourceproto.JoinProbe(sourceproto.GarrysMod))
}
