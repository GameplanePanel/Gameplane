package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/GameplanePanel/gameplane/gameproto"
)

// serveTCP accepts connections on l until ctx is cancelled or Accept fails.
// ctx is the listener's context only: each accepted connection is handled
// as a session in sessions, under the sessions' own context, so closing
// the listener on shutdown does not cut connections already accepted.
//
// Each accepted connection is handled in its own goroutine, but only after
// acquiring a slot in sem — bounding the number of concurrent handler
// goroutines so an unauthenticated port scan can't spawn an unbounded
// number of them. When sem is full, Accept simply isn't called again until
// a slot frees, so excess connections queue in the OS accept backlog
// instead of piling up as goroutines.
func serveTCP(ctx context.Context, l net.Listener, port PortConfig, w wakeRequester, cfg Config, sem chan struct{}, sessions *sessionGroup, errCh chan<- error) {
	go func() {
		<-ctx.Done()
		_ = l.Close()
	}()

	for {
		conn, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			select {
			case errCh <- fmt.Errorf("accept on port %d: %w", port.ContainerPort, err):
			default:
			}
			return
		}
		if ctx.Err() != nil {
			// Accepted concurrently with shutdown: don't start a new
			// session for it.
			_ = conn.Close()
			return
		}

		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			_ = conn.Close()
			return
		}

		sessions.start(func(sessCtx context.Context) {
			defer func() { <-sem }()
			handleTCPConnection(sessCtx, conn, port, w, cfg)
		})
	}
}

// handleTCPConnection dispatches an accepted connection to its protocol
// handler. Every path through the handlers eventually returns (deadline,
// EOF, or classification failure), at which point this defer closes it.
//
// The game-direct address is resolved once, here, from cfg/port — the
// protocol handlers below take it as a plain string precisely so they don't
// depend on Config or DNS resolution themselves, which is what lets tests
// drive them directly against a loopback listener standing in for the game
// pod.
func handleTCPConnection(ctx context.Context, conn net.Conn, port PortConfig, w wakeRequester, cfg Config) {
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("close connection: %v", err)
		}
	}()

	addr := gameDirectAddr(cfg, port)
	if port.WakeProtocol == "generic" {
		handleGeneric(ctx, conn, w, addr, cfg.WakeDeadline)
	} else {
		handleRegistryProtocol(ctx, conn, w, addr, port.WakeProtocol, cfg.WakeDeadline)
	}
}

// handleRegistryProtocol classifies an incoming connection using a registered
// protocol Classifier. It replaces the hardcoded handleMinecraft/handleTerraria
// dispatch with a registry-based lookup, making protocol addition a matter of
// registry entry + Classifier implementation with zero edits to sentinel.
//
// The connection is wrapped in a *bufio.Reader exactly once, and every
// subsequent read — classification, and later the client-to-game copy in
// proxyBidirectional — goes through that same reader. Reading the raw
// net.Conn again after this point would drop whatever gameproto's internal
// bufio.Reader already buffered past the handshake (the exact bug class
// gameproto #196 fixed).
func handleRegistryProtocol(ctx context.Context, conn net.Conn, w wakeRequester, upstreamAddr string, protocol string, deadline time.Duration) {
	classifier, ok := gameproto.Lookup(protocol)
	if !ok {
		// Should not happen if parsePortsConfig validated properly, but log it defensively.
		log.Printf("protocol %q not found in registry (internal error, this should have been caught at startup)", protocol)
		return
	}

	br := bufio.NewReader(conn)
	_ = conn.SetReadDeadline(time.Now().Add(classifyReadTimeout))
	result, err := classifier.Classify(br)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return
	}

	switch result.Kind {
	case gameproto.Status:
		// Only send status response if the protocol supports out-of-band status pings.
		if classifier.SupportsStatusPing() {
			reply, buildErr := classifier.BuildStatusResponse(minecraftAsleepStatusJSON)
			if buildErr != nil {
				log.Printf("build %s status response: %v", protocol, buildErr)
				return
			}
			_, _ = conn.Write(reply)
		}

	case gameproto.Join:
		// Build a bounce function that sends a protocol-native disconnect message
		// when the wake deadline expires.
		bounce := func(c net.Conn) {
			disconnect, err := classifier.BuildDisconnect(wakingUpMessage)
			if err != nil {
				log.Printf("build %s disconnect: %v", protocol, err)
				return
			}
			_, _ = c.Write(disconnect)
		}

		handleJoin(ctx, conn, br, w, joinParams{
			upstreamAddr: upstreamAddr,
			deadline:     deadline,
			pollInterval: defaultPollInterval,
			consumed:     result.Consumed,
			bounce:       bounce,
		})

	case gameproto.Unknown:
		// Unrecognized bytes: close without waking (deferred by the caller).
	}
}

// handleGeneric treats a completed TCP connection as a join outright — a
// generic wakeProtocol has no handshake to parse, so there's nothing to
// classify. There is also no protocol-native way to bounce a generic
// client, so a deadline expiry just closes the connection.
func handleGeneric(ctx context.Context, conn net.Conn, w wakeRequester, upstreamAddr string, deadline time.Duration) {
	br := bufio.NewReader(conn)
	handleJoin(ctx, conn, br, w, joinParams{
		upstreamAddr: upstreamAddr,
		deadline:     deadline,
		pollInterval: defaultPollInterval,
		consumed:     nil,
		bounce:       nil,
	})
}

// joinParams bundles what handleJoin needs to hold a connection open across
// a wake.
type joinParams struct {
	upstreamAddr string
	deadline     time.Duration
	pollInterval time.Duration
	// consumed is any handshake bytes already read off the client
	// connection that must be replayed to the game pod once it's up, per
	// gameproto's replay contract.
	consumed []byte
	// bounce, if non-nil, sends a protocol-native "try again" message to
	// the client when the deadline expires before the game pod comes up.
	bounce func(net.Conn)
}

// handleJoin is the shared hold/poll/proxy path for every wakeProtocol:
// request a wake, then poll the game-direct Service until it accepts a
// connection or the deadline expires. On success, the consumed handshake
// bytes are replayed to the game pod before the connection is proxied
// bidirectionally; on timeout, the connection is bounced (if a bounce
// function is set) and closed.
func handleJoin(ctx context.Context, conn net.Conn, br *bufio.Reader, w wakeRequester, p joinParams) {
	joinCtx, cancelJoin := context.WithTimeout(ctx, p.deadline)
	defer cancelJoin()
	if err := w.RequestWake(joinCtx); err != nil {
		log.Printf("request wake: %v", err)
	}

	upstream, err := waitForUpstream(joinCtx, p.upstreamAddr, p.deadline, p.pollInterval)
	if err != nil {
		if p.bounce != nil {
			p.bounce(conn)
		}
		return
	}
	cancelJoin()
	defer func() {
		if err := upstream.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Printf("close upstream connection: %v", err)
		}
	}()

	if len(p.consumed) > 0 {
		if _, err := upstream.Write(p.consumed); err != nil {
			log.Printf("replay consumed handshake bytes: %v", err)
			return
		}
	}

	proxyBidirectional(ctx, upstream, conn, br)
}

// waitForUpstream dials addr repeatedly until it accepts a connection or
// deadline elapses (bounded further by ctx). This is the hold: while the
// operator brings the real game pod up, the client's TCP connection to the
// sentinel stays open and this loop is what's waiting on the other side.
func waitForUpstream(ctx context.Context, addr string, deadline, pollInterval time.Duration) (net.Conn, error) {
	deadlineCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	dialer := &net.Dialer{}
	for {
		conn, err := dialer.DialContext(deadlineCtx, "tcp", addr)
		if err == nil {
			return conn, nil
		}

		select {
		case <-deadlineCtx.Done():
			return nil, deadlineCtx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// closeWriter is implemented by *net.TCPConn (and similar), letting
// proxyBidirectional half-close a direction instead of only ever fully
// closing both connections at once.
type closeWriter interface {
	CloseWrite() error
}

// proxyBidirectional copies bytes both ways between upstream (the game
// pod) and downstream (the client), reading the downstream side through
// downstreamReader rather than downstream directly — this must be the same
// *bufio.Reader classification already read from, so any bytes it buffered
// past the handshake aren't dropped.
//
// It waits for BOTH directions to finish before returning: when one
// direction hits EOF, it half-closes the write side of the other
// connection (if supported) so that side can still drain any remaining
// data already in flight, rather than being killed mid-copy. Only once
// both io.Copy calls have returned are both connections fully closed.
//
// ctx is the session context from run's sessionGroup, not the listener
// context: SIGTERM alone does not cancel it. It is cancelled only when the
// shutdown drain times out or a listener fails fatally, and only then are
// both copies cut short.
func proxyBidirectional(ctx context.Context, upstream, downstream net.Conn, downstreamReader io.Reader) {
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, downstreamReader)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(downstream, upstream)
		closeWrite(downstream)
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		// The shutdown drain ran out (or a listener failed fatally): force
		// both copies to unblock immediately rather than waiting for them
		// to notice on their own.
	}
	_ = upstream.Close()
	_ = downstream.Close()
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(closeWriter); ok {
		_ = cw.CloseWrite()
	}
}
