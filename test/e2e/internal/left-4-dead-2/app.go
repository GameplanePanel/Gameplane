// Package main joins a Left 4 Dead 2 server as a player (JOINED depth).
package main

import (
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/sourceproto"
)

func main() {
	probecli.Main(90*time.Second, sourceproto.JoinProbe(sourceproto.Left4Dead2))
}
