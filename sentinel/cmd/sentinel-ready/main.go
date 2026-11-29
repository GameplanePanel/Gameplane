// Command sentinel-ready is the kubelet exec probe for the wake sentinel.
package main

import (
	"context"
	"log"

	"github.com/GameplanePanel/gameplane/sentinel/internal/readiness"
)

func main() {
	if err := readiness.Check(context.Background(), readiness.Address); err != nil {
		log.Fatal(err)
	}
}
