// Package main joins a 7 Days to Die server as a real client (JOINED depth).
package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/7-days-to-die/sdtdproto"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/litenet"
	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/probecli"
)

// joinPortOffset is the distance from the advertised port to the UDP port that
// players' game traffic uses.
const joinPortOffset = 2

func main() {
	probecli.Main(time.Minute, join)
}

func join(ctx context.Context, addr string) (joindepth.JoinDepth, string, error) {
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return -1, "", fmt.Errorf("parse address: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return -1, "", fmt.Errorf("parse port: %w", err)
	}
	player, err := sdtdproto.Join(ctx, net.JoinHostPort(host, strconv.Itoa(port+joinPortOffset)), "gameplane-bot")
	if errors.Is(err, sdtdproto.ErrDenied) || errors.Is(err, litenet.ErrRejected) {
		return joindepth.QUERY, "", err
	}
	if err != nil {
		return -1, "", err
	}
	return joindepth.JOINED, fmt.Sprintf("server %s created the player as entity %d", player.Version, player.EntityID), nil
}
