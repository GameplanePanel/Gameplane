// Command sentinel is the wake-on-connect daemon that runs as a pod in
// place of a sleeping game server. It listens on the server's advertised
// ports, classifies inbound connections using gameproto, and — for a real
// join attempt — patches the GameServer's wake-request annotation and holds
// the connection open until the operator brings the real game pod up, then
// hands the connection through.
//
// Configuration and contract (see operator/internal/controller/gameserver_sentinel.go
// on the operator side, which is authoritative):
//
//   - Env: GAMESERVER_NAME, GAMESERVER_NAMESPACE, PORTS_CONFIG.
//   - PORTS_CONFIG is a comma-separated "port:protocol:wakeProtocol" list,
//     e.g. "25565:TCP:minecraft,19133:UDP:generic". Stray/leading/trailing
//     commas are tolerated.
//   - Waking a server means patching the GameServer annotation
//     "gameplane.local/idle-wake-requested" with a fresh token via a JSON
//     merge patch, so any other annotations already on the object survive.
//     The RBAC the operator grants this pod's ServiceAccount is exactly
//     "get" + "patch" on that one named GameServer — nothing else.
//   - The real game pod, once up, is reachable at
//     "<GAMESERVER_NAME>-game-direct.<GAMESERVER_NAMESPACE>.svc.cluster.local".
package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Version is overridden at build time via -ldflags (see Dockerfile).
var Version = "dev"

const (
	// idleWakeRequestedAnnotation must match
	// operator/internal/controller/gameserver_idle.go's
	// IdleWakeRequestedAnnotation exactly: the operator watches for this
	// annotation to change to know a wake was requested.
	idleWakeRequestedAnnotation = "gameplane.local/idle-wake-requested"

	// wakingUpMessage is the protocol-native disconnect/bounce reason sent
	// to a client that gave up (deadline expired) waiting for the real
	// game pod to come up.
	wakingUpMessage = "Server is waking up, try again in a moment."

	// minecraftAsleepStatusJSON is the server-list ping reply sent for a
	// Status handshake without ever waking the server.
	minecraftAsleepStatusJSON = `{"version":{"name":"Asleep","protocol":0},"players":{"max":0,"online":0,"sample":[]},"description":{"text":"Asleep — joining wakes it"}}`

	// classifyReadTimeout bounds how long the sentinel waits for a client
	// to finish sending its handshake before giving up and closing.
	classifyReadTimeout = 5 * time.Second

	// defaultPollInterval is how often waitForUpstream retries dialing the
	// game-direct Service while holding a connection open.
	defaultPollInterval     = 250 * time.Millisecond
	defaultWakePatchTimeout = 5 * time.Second

	// defaultShutdownDrainTimeout bounds how long the sentinel keeps
	// in-flight sessions alive after it is told to shut down (see
	// Config.ShutdownDrainTimeout). It must match the operator's
	// sentinelShutdownDrainTimeout in gameserver_sentinel.go, which also
	// sizes the pod's terminationGracePeriodSeconds to cover it.
	defaultShutdownDrainTimeout = 4 * time.Hour
)

func main() {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	dynClient, err := newInClusterDynamicClient()
	if err != nil {
		log.Fatalf("kubernetes client: %v", err)
	}
	w := newWaker(dynClient.Resource(gameServerGVR).Namespace(cfg.GameServerNamespace), cfg.GameServerName, cfg.WakePatchInterval)

	log.Printf("sentinel %s starting for %s/%s", Version, cfg.GameServerNamespace, cfg.GameServerName)

	ctx, cancel := context.WithCancel(context.Background())
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		sig := <-sigCh
		log.Printf("received signal %v, shutting down", sig)
		cancel()
	}()

	err = run(ctx, cfg, w)
	cancel()
	signal.Stop(sigCh)
	if err != nil {
		// Exit non-zero so the container restarts (and the restart count
		// makes the failure visible) instead of the pod staying Ready
		// with a dead port.
		log.Fatalf("sentinel exiting: %v", err)
	}
}

// sessionGroup tracks the per-connection handler goroutines ("sessions")
// separately from the listeners that spawn them, so shutdown can stop
// accepting new connections without cutting the ones already in flight.
//
// ctx is the sessions' own context: it is NOT the listener context, and is
// only cancelled once the shutdown drain is over (or on a fatal listener
// error). A handed-through connection's proxyBidirectional therefore keeps
// copying after SIGTERM until both directions finish on their own.
type sessionGroup struct {
	ctx    context.Context
	wg     sync.WaitGroup
	active atomic.Int64
}

// start registers one session and runs fn in its own goroutine.
func (g *sessionGroup) start(fn func(ctx context.Context)) {
	g.wg.Add(1)
	g.active.Add(1)
	go func() {
		defer g.wg.Done()
		defer g.active.Add(-1)
		fn(g.ctx)
	}()
}

// drain waits up to timeout for every session to finish on its own, then
// calls cancel (force-closing whatever is left) and waits for the
// stragglers to exit. timeout <= 0 cancels immediately.
func (g *sessionGroup) drain(timeout time.Duration, cancel context.CancelFunc) {
	done := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(done)
	}()

	if n := g.active.Load(); n > 0 && timeout > 0 {
		log.Printf("listeners closed; waiting up to %v for %d in-flight session(s) to finish", timeout, n)
		timer := time.NewTimer(timeout)
		select {
		case <-done:
			timer.Stop()
		case <-timer.C:
			log.Printf("shutdown drain of %v elapsed with %d session(s) still open; closing them", timeout, g.active.Load())
		}
	}
	cancel()
	<-done
}

// run starts a listener (TCP) or reader (UDP) for every configured,
// non-"none" port and blocks until ctx is cancelled or a listener reports a
// fatal error.
//
// On ctx cancellation (SIGTERM) every listener stops immediately, so no new
// connection is accepted, but sessions already in flight — notably a
// connection already handed through to the game pod — are left to finish
// on their own for up to cfg.ShutdownDrainTimeout (see sessionGroup). run
// returns nil once they have.
//
// A fatal listener error (a UDP bind failure, an Accept or ReadFrom error)
// is logged and returned as soon as it happens: the other listeners are
// stopped and every session is closed without a drain, because a sentinel
// with a dead port must restart rather than keep looking healthy.
func run(ctx context.Context, cfg Config, w wakeRequester) error {
	listenCtx, stopListening := context.WithCancel(ctx)
	defer stopListening()
	sessCtx, cancelSessions := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelSessions()
	sessions := &sessionGroup{ctx: sessCtx}

	sem := make(chan struct{}, cfg.MaxConnections)
	errCh := make(chan error, len(cfg.Ports)+1)
	var listeners sync.WaitGroup

	var fatal error
	hasListeners := false
	lc := &net.ListenConfig{}
	for _, port := range cfg.Ports {
		if !wantsListener(port) {
			continue
		}
		hasListeners = true
		port := port

		if port.Protocol == "UDP" {
			pc, err := lc.ListenPacket(listenCtx, "udp", fmt.Sprintf(":%d", port.ContainerPort))
			if err != nil {
				fatal = fmt.Errorf("listen udp :%d: %w", port.ContainerPort, err)
				break
			}
			listeners.Add(1)
			go func() {
				defer listeners.Done()
				defer func() { _ = pc.Close() }()
				serveUDPPackets(listenCtx, pc, port, w, cfg, errCh)
			}()
			continue
		}

		l, err := lc.Listen(listenCtx, "tcp", fmt.Sprintf(":%d", port.ContainerPort))
		if err != nil {
			fatal = fmt.Errorf("listen tcp :%d: %w", port.ContainerPort, err)
			break
		}
		listeners.Add(1)
		go func() {
			defer listeners.Done()
			serveTCP(listenCtx, l, port, w, cfg, sem, sessions, errCh)
		}()
	}

	var ready net.PacketConn
	if fatal == nil && hasListeners && cfg.readinessAddress != "" {
		// Connecting a Unix datagram socket proves its peer is bound. The
		// probe sends no traffic, so there is no readiness accept/read loop.
		ready, fatal = lc.ListenPacket(listenCtx, "unixgram", cfg.readinessAddress)
		if fatal != nil {
			fatal = fmt.Errorf("bind readiness socket: %w", fatal)
		}
	}
	if fatal == nil {
		select {
		case fatal = <-errCh:
		case <-ctx.Done():
		}
	}

	if ready != nil {
		_ = ready.Close()
	}
	stopListening()
	listeners.Wait()

	if fatal != nil {
		log.Printf("listener failed, shutting down: %v", fatal)
		sessions.drain(0, cancelSessions)
		return fatal
	}
	sessions.drain(cfg.ShutdownDrainTimeout, cancelSessions)
	return nil
}
