// Package main joins a Team Fortress 2 server as a player (JOINED depth).
package main

import (
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/sourceproto"
)

func main() {
	probecli.Main(time.Minute, sourceproto.JoinProbe(sourceproto.Source2013))
}
