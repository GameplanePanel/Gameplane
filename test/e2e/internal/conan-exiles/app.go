// Package main probes a Conan Exiles server with a Steam A2S query (QUERY depth).
package main

import (
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
)

func main() {
	probecli.Main(15*time.Second, probecli.QueryA2S)
}
