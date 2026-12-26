package main

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

type bench struct {
	cfg     config
	c       *cluster
	tr      *tracker
	hb      *heartbeats
	admin   *apiSession
	viewers []*apiSession
	result  *Result
	extra   int // single-op servers created so far
	// lastStarts holds each process's start time at the last stability reading.
	lastStarts map[string]float64
}

func serverName(i int) string { return fmt.Sprintf("sb-%04d", i) }

func (b *bench) save() {
	if err := b.result.write(b.cfg.out); err != nil {
		progress("write results: %v", err)
	}
}

// bringUp creates servers prev..n-1 and waits for all n to be Running.
func (b *bench) bringUp(ctx context.Context, prev int, s *Step) error {
	n := s.N
	s.BringUp.Requested = n - prev
	if err := b.c.ensureNodes(ctx, (n+serversPerNode-1)/serversPerNode); err != nil {
		return err
	}
	indices := make([]int, 0, n-prev)
	for i := prev; i < n; i++ {
		indices = append(indices, i)
	}
	if err := forEach(indices, func(i int) error {
		return b.c.createPV(ctx, fmt.Sprintf("%04d", i), serverName(i))
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, b.cfg.stepTimeout)
	defer cancel()
	progress("N=%d creating %d servers", n, len(indices))
	collected := make(chan windowData, 1)
	brought := make(chan struct{})
	go func() { collected <- b.c.collectWindow(ctx, b.cfg.systemNamespace, brought) }()
	defer func() {
		close(brought)
		m := summarize(<-collected)
		s.BringUp.Metrics = &m
	}()
	start := time.Now()
	created := make([]time.Time, n-prev)
	var pace <-chan time.Time
	if b.cfg.bringupQPS > 0 {
		tick := time.NewTicker(max(time.Duration(float64(time.Second)/b.cfg.bringupQPS), time.Microsecond))
		defer tick.Stop()
		pace = tick.C
	}
	var failed atomic.Int64
	createErr := forEach(indices, func(i int) error {
		if pace != nil {
			select {
			case <-pace:
			case <-ctx.Done():
				failed.Add(1)
				return ctx.Err()
			}
		}
		created[i-prev] = time.Now()
		err := b.c.createServer(ctx, serverName(i))
		if err != nil {
			failed.Add(1)
		}
		return err
	})
	if createErr != nil {
		s.addError("create: %s", firstLine(createErr))
	}
	running := func() int {
		count := 0
		for _, i := range indices {
			if _, ok := b.tr.runningAt(serverName(i)); ok {
				count++
			}
		}
		return count
	}
	next := time.Now()
	waitErr := waitFor(ctx, 500*time.Millisecond, func() bool {
		r := running()
		if time.Now().After(next) {
			progress("N=%d running %d/%d", n, r, len(indices))
			next = time.Now().Add(15 * time.Second)
		}
		// Servers whose create failed will never run; do not wait for them.
		return r >= len(indices)-int(failed.Load())
	})
	var took, podTook []float64
	var last time.Time
	for _, i := range indices {
		if at, ok := b.tr.podReadyAt(serverName(i)); ok {
			podTook = append(podTook, at.Sub(created[i-prev]).Seconds())
		}
		if at, ok := b.tr.runningAt(serverName(i)); ok {
			took = append(took, at.Sub(created[i-prev]).Seconds())
			if at.After(last) {
				last = at
			}
		}
	}
	s.BringUp.Running = len(took)
	s.BringUp.ToRunning = distOf(took)
	s.BringUp.ToPodReady = distOf(podTook)
	if waitErr != nil {
		last = time.Now()
	}
	s.BringUp.WallSeconds = last.Sub(start).Seconds()
	s.BringUp.ServersPerSecond = perSecond(float64(len(took)), s.BringUp.WallSeconds)
	if waitErr != nil {
		for reason, count := range b.tr.stuckReasons() {
			s.addError("%d servers not Running, %s", count, reason)
		}
		return fmt.Errorf("only %d/%d servers Running: %w", len(took), len(indices), waitErr)
	}
	if createErr != nil {
		return fmt.Errorf("only %d/%d servers created: %s", len(indices)-int(failed.Load()), len(indices), firstLine(createErr))
	}
	return nil
}

func firstLine(err error) string {
	line, _, _ := strings.Cut(err.Error(), "\n")
	return line
}

// steady settles, then measures metrics, heartbeats and API routes under
// dashboard load. The returned stop ends the load. finished is false when ctx
// ended first.
func (b *bench) steady(ctx context.Context, s *Step) (stop func(), finished bool) {
	progress("N=%d settling %s", s.N, b.cfg.settle)
	select {
	case <-ctx.Done():
		return func() {}, false
	case <-time.After(b.cfg.settle):
	}
	progress("N=%d measuring for %s with %d viewers", s.N, b.cfg.window, len(b.viewers))
	rec := newRecorder(s.N)
	b.hb.take()
	stop = startLoad(ctx, b.viewers, rec, b.cfg.namespace, s.N)
	windowCtx, cancel := context.WithTimeout(ctx, b.cfg.window)
	defer cancel()
	w := b.c.collectWindow(ctx, b.cfg.systemNamespace, windowCtx.Done())
	hb := b.hb.take()
	for range 10 {
		probe(ctx, b.admin, rec, routeList, "/servers?namespace="+b.cfg.namespace)
	}
	m := summarize(w)
	routes, fleet := rec.snapshot()
	s.Metrics, s.Heartbeats, s.Routes, s.Fleet = &m, &hb, routes, &fleet
	for _, p := range scrapeProblems(w) {
		s.addError("%s", p)
	}
	if hb.Active < s.N {
		s.addError("only %d of %d servers had a ready pod sending heartbeats", hb.Active, s.N)
	}
	if hb.Errors > 0 || hb.Late > 0 {
		s.addError("heartbeats: %d errors, %d late %s", hb.Errors, hb.Late, hb.LastError)
	}
	for _, r := range routes {
		if r.Errors > 0 || len(r.Non2xx) > 0 {
			s.addError("%s: %d errors, non-2xx %s", r.Route, r.Errors, codes(r.Non2xx))
		}
	}
	if len(b.viewers) > 0 && (fleet.Checked == 0 || fleet.Partial || fleet.MinItems < s.N) {
		s.addError("fleet reads: checked %d, fewest items %d of %d, partial %t",
			fleet.Checked, fleet.MinItems, s.N, fleet.Partial)
	}
	for _, c := range m.Controllers {
		if c.Errors > 0 {
			s.addError("controller %s: %.0f reconcile errors", c.Name, c.Errors)
		}
	}
	return stop, ctx.Err() == nil
}
