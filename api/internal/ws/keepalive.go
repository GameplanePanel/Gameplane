package ws

import (
	"context"
	"time"

	"github.com/coder/websocket"
)

const webSocketPingInterval = 20 * time.Second

// keepWebSocketAlive keeps an idle socket active through reverse proxies.
// The stream's read pump handles pongs and its context retains authorization
// cancellation. A peer that stops answering is disconnected.
func keepWebSocketAlive(ctx context.Context, conn *websocket.Conn, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, interval)
			err := conn.Ping(pingCtx)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					_ = conn.CloseNow()
				}
				return
			}
		}
	}
}
