package pki

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// drainTime is how long a closed connection still takes what the other side
// had already sent.
const drainTime = time.Second

// ListenAndServeTLS serves on the server's address with its TLSConfig, like
// the method of http.Server, and ends each connection in order. The context is
// for opening the port only: Shutdown or Close ends the serving.
//
// Over TLS, http.Server closes a connection without waiting for bytes on their
// way: the rest of a request it refused, or the caller's own goodbye. The
// kernel answers those with a reset, and one reset makes `kubectl port-forward`
// drop every connection it carries.
func ListenAndServeTLS(ctx context.Context, server *http.Server) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", server.Addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", server.Addr, err)
	}
	return server.ServeTLS(orderlyListener{listener}, "", "")
}

type orderlyListener struct{ net.Listener }

func (l orderlyListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if half, ok := conn.(halfCloser); ok {
		return &orderlyConn{halfCloser: half}, nil
	}
	return conn, nil
}

type halfCloser interface {
	net.Conn
	CloseWrite() error
}

// orderlyConn says that it is done before it stops listening to the other side.
type orderlyConn struct {
	halfCloser
	closed  atomic.Bool
	reading sync.Mutex
}

func (c *orderlyConn) Read(p []byte) (int, error) {
	c.reading.Lock()
	defer c.reading.Unlock()
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	n, err := c.halfCloser.Read(p)
	if err != nil && c.closed.Load() {
		return n, net.ErrClosed
	}
	return n, err
}

func (c *orderlyConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, net.ErrClosed
	}
	return c.halfCloser.Write(p)
}

// Close returns at once. What the other side still sends is thrown away for a
// moment in the background.
func (c *orderlyConn) Close() error {
	if c.closed.Swap(true) {
		return net.ErrClosed
	}
	// Whoever still reads or writes gives up now.
	err := errors.Join(c.SetDeadline(time.Unix(1, 0)), c.CloseWrite())
	if err != nil {
		// The other side is gone already.
		return c.halfCloser.Close()
	}
	go func() {
		c.reading.Lock()
		defer c.reading.Unlock()
		if c.halfCloser.SetReadDeadline(time.Now().Add(drainTime)) == nil {
			_, _ = io.Copy(io.Discard, c.halfCloser)
		}
		_ = c.halfCloser.Close()
	}()
	return nil
}
