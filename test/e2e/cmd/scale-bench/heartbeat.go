package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
)

const (
	heartbeatInterval = 20 * time.Second
	// A gap above this between two successful heartbeats counts as late.
	heartbeatLate = 25 * time.Second
)

// HeartbeatStats covers one measurement window.
type HeartbeatStats struct {
	Active    int     `json:"active"`
	Sent      int     `json:"sent"`
	Errors    int     `json:"errors"`
	Late      int     `json:"late"`
	P95Millis float64 `json:"p95Ms"`
	LastError string  `json:"lastError,omitempty"`
}

// heartbeats stands in for the agents of all ready pods.
type heartbeats struct {
	ctx       context.Context
	dyn       dynamic.Interface
	namespace string

	mu        sync.Mutex
	wg        sync.WaitGroup
	cancels   map[string]context.CancelFunc
	sent      int
	errs      int
	late      int
	latencies []float64
	lastErr   string
}

func newHeartbeats(ctx context.Context, dyn dynamic.Interface, namespace string) *heartbeats {
	return &heartbeats{ctx: ctx, dyn: dyn, namespace: namespace, cancels: map[string]context.CancelFunc{}}
}

// set starts or stops the heartbeat of one server. Real servers have an agent.
func (h *heartbeats) set(server string, ready bool, podUID string) {
	if strings.HasPrefix(server, realPrefix) {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	cancel, running := h.cancels[server]
	switch {
	case ready && !running && h.ctx.Err() == nil:
		ctx, c := context.WithCancel(h.ctx)
		h.cancels[server] = c
		h.wg.Add(1)
		go h.run(ctx, server, podUID)
	case !ready && running:
		cancel()
		delete(h.cancels, server)
	}
}

func (h *heartbeats) run(ctx context.Context, server, podUID string) {
	defer h.wg.Done()
	// Like the agent, whose first heartbeat follows its first tick.
	next := time.Now().Add(heartbeatInterval)
	var lastOK time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(next)):
		}
		start := time.Now()
		err := h.send(ctx, server, podUID)
		if ctx.Err() != nil {
			return
		}
		h.mu.Lock()
		switch {
		case apierrors.IsNotFound(err): // the server is being deleted
		case err != nil:
			h.errs++
			h.lastErr = err.Error()
		default:
			h.sent++
			h.latencies = append(h.latencies, float64(time.Since(start).Microseconds())/1000)
			if !lastOK.IsZero() && time.Since(lastOK) > heartbeatLate {
				h.late++
			}
			lastOK = time.Now()
		}
		h.mu.Unlock()
		// Like a ticker: ticks missed while a send was stuck are dropped.
		for !next.After(time.Now()) {
			next = next.Add(heartbeatInterval)
		}
	}
}

// heartbeatPatch builds the body the agent sends (agent/internal/heartbeat).
func heartbeatPatch(now time.Time, podUID string) ([]byte, error) {
	at := now.UTC().Format(time.RFC3339)
	online := randInt(20)
	return json.Marshal(map[string]any{"status": map[string]any{"agent": map[string]any{
		"lastHeartbeat":      at,
		"playerQuery":        map[string]string{"podUID": podUID, "observedAt": at},
		"version":            "scale-bench",
		"gameVersion":        nil,
		"playersOnline":      online,
		"playersMax":         20,
		"cpuMillicores":      100 + randInt(900),
		"cpuLimitMillicores": 2000,
		"memoryBytes":        (512 + randInt(1024)) << 20,
		"memoryLimitBytes":   int64(2) << 30,
		"diskUsedBytes":      (100 + randInt(500)) << 20,
		"diskTotalBytes":     int64(1) << 30,
	}}})
}

func (h *heartbeats) send(ctx context.Context, server, podUID string) error {
	body, err := heartbeatPatch(time.Now(), podUID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, heartbeatInterval)
	defer cancel()
	_, err = h.dyn.Resource(serverGVR).Namespace(h.namespace).
		Patch(ctx, server, types.MergePatchType, body, metav1.PatchOptions{}, "status")
	return err
}

// take returns the statistics since the previous call and resets them.
func (h *heartbeats) take() HeartbeatStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := HeartbeatStats{
		Active: len(h.cancels), Sent: h.sent, Errors: h.errs, Late: h.late,
		P95Millis: distOf(h.latencies).P95, LastError: h.lastErr,
	}
	h.sent, h.errs, h.late, h.latencies, h.lastErr = 0, 0, 0, nil, ""
	return s
}
