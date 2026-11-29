// Package readiness defines the sentinel's Pod-local listener readiness signal.
package readiness

import (
	"context"
	"net"
)

// Address is a Linux abstract Unix datagram socket. It needs no writable
// filesystem and the kernel releases it when the sentinel exits.
const Address = "@gameplane-sentinel-ready"

// Check connects without sending a packet or touching a game listener.
func Check(ctx context.Context, address string) error {
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unixgram", address)
	if err != nil {
		return err
	}
	return conn.Close()
}
