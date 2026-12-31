package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// serveUDPPackets applies the packet-counting wake heuristic to one UDP port.
// Unlike TCP, there is no connection to accept and hold — a UDP "packet"
// is fire-and-forget, so there's nothing to keep open while the server
// wakes. Instead, N packets from the same source within a window are taken
// as a real player (rather than a single stray probe), which then triggers
// a wake; the packet itself is simply dropped either way, since forwarding
// it anywhere useful would require the game pod to already be up.
func serveUDPPackets(ctx context.Context, pc net.PacketConn, port PortConfig, w wakeRequester, cfg Config, errCh chan<- error) {

	// Belt-and-suspenders shutdown: Close() unblocks a ReadFrom that's
	// already parked waiting for a packet, and the read deadline below
	// bounds the (much smaller) window between checking ctx and the next
	// ReadFrom call. Either alone would do; together they guarantee this
	// goroutine actually exits on SIGTERM instead of blocking forever on a
	// UDP port nobody is sending to.
	go func() {
		<-ctx.Done()
		_ = pc.Close()
	}()

	heuristic := newUDPHeuristic(cfg.UDPThreshold, cfg.UDPWindow, cfg.UDPMaxSources)
	sweepCtx, cancelSweep := context.WithCancel(ctx)
	defer cancelSweep()
	go heuristic.sweepLoop(sweepCtx, cfg.UDPWindow)
	wakeWorker := newUDPWakeWorker(sweepCtx, w)
	defer func() {
		cancelSweep()
		<-wakeWorker.done
	}()

	buf := make([]byte, 2048)
	for {
		_ = pc.SetReadDeadline(time.Now().Add(time.Second))
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				continue
			}
			select {
			case errCh <- fmt.Errorf("read udp :%d: %w", port.ContainerPort, err):
			default:
			}
			return
		}
		if n == 0 {
			continue
		}

		if heuristic.shouldWake(addr.String(), time.Now()) {
			wakeWorker.request()
		}
	}
}

// udpSourceState tracks one source address's recent packet timestamps and
// whether it has already triggered a wake.
type udpSourceState struct {
	packets  []time.Time
	lastSeen time.Time
	wokenAt  time.Time
}

// udpHeuristic implements the "N packets from one source within a window"
// join heuristic for UDP ports, which have no handshake to classify and no
// connection to hold open.
type udpHeuristic struct {
	threshold  int
	window     time.Duration
	maxSources int

	mu      sync.Mutex
	sources map[string]*udpSourceState
}

func newUDPHeuristic(threshold int, window time.Duration, maxSources int) *udpHeuristic {
	return &udpHeuristic{
		threshold:  threshold,
		window:     window,
		maxSources: maxSources,
		sources:    make(map[string]*udpSourceState),
	}
}

// shouldWake records a packet from key (a UDP remote address) and reports
// whether it just pushed that source over the wake threshold within the
// configured window.
//
// An internet-facing UDP port sees arbitrary, spoofable source addresses,
// and an attacker can churn through many of them, so the per-source map is
// bounded: once maxSources distinct sources are tracked, the
// least-recently-active one is evicted to make room for a new one rather
// than letting the map grow without bound. sweepLoop separately evicts
// sources that have simply gone quiet, so a burst of scanners doesn't leave
// the map pinned at maxSources long after they move on.
func (h *udpHeuristic) shouldWake(key string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	st, ok := h.sources[key]
	if !ok {
		if len(h.sources) >= h.maxSources {
			h.evictOldestLocked()
		}
		st = &udpSourceState{}
		h.sources[key] = st
	}
	st.lastSeen = now

	if !st.wokenAt.IsZero() && now.Sub(st.wokenAt) < h.window {
		// Already requested a wake for this source recently; suppress
		// further counting until the window passes so every subsequent
		// packet during the wake doesn't re-trigger the (already
		// coalescing) RequestWake call.
		return false
	}

	filtered := st.packets[:0]
	for _, t := range st.packets {
		if now.Sub(t) < h.window {
			filtered = append(filtered, t)
		}
	}
	filtered = append(filtered, now)
	st.packets = filtered

	if len(filtered) < h.threshold {
		return false
	}

	st.wokenAt = now
	st.packets = nil
	return true
}

// evictOldestLocked removes the least-recently-active source. Callers must
// hold h.mu.
func (h *udpHeuristic) evictOldestLocked() {
	var oldestKey string
	var oldestSeen time.Time
	for k, v := range h.sources {
		if oldestKey == "" || v.lastSeen.Before(oldestSeen) {
			oldestKey = k
			oldestSeen = v.lastSeen
		}
	}
	if oldestKey != "" {
		delete(h.sources, oldestKey)
	}
}

// sweepLoop periodically evicts sources that have gone quiet. It runs until
// ctx is cancelled.
func (h *udpHeuristic) sweepLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			h.sweepOnce(now)
		}
	}
}

// sweepOnce removes sources whose last packet is older than twice the
// window — well past the point where they could still contribute to a
// threshold decision.
func (h *udpHeuristic) sweepOnce(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, v := range h.sources {
		if now.Sub(v.lastSeen) > h.window*2 {
			delete(h.sources, k)
		}
	}
}
