package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"time"
)

const (
	lifecycleTimeout = 5 * time.Minute
	countRefresh     = 70 * time.Second
	// The counts are taken as settled after countSettled reads in a row that
	// equal the one before, and after countReads reads in any case.
	countSettled = 2
	countReads   = 8
)

// Cycle is one load phase followed by one quiet phase.
type Cycle struct {
	Number          int            `json:"number"`
	Sessions        []SessionStats `json:"sessions"`
	Routes          []RouteStats   `json:"routes"`
	Heartbeats      HeartbeatStats `json:"heartbeats"`
	CreateSeconds   []float64      `json:"createSeconds,omitempty"`
	DeleteSeconds   []float64      `json:"deleteSeconds,omitempty"`
	StopSeconds     []float64      `json:"stopSeconds,omitempty"`
	StartSeconds    []float64      `json:"startSeconds,omitempty"`
	ReconcileErrors float64        `json:"reconcileErrors"`
	Problems        []string       `json:"problems,omitempty"`
}

func (c *Cycle) problem(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	c.Problems = append(c.Problems, msg)
	progress("cycle %d problem: %s", c.Number, msg)
}

// Soak is the result of a stability run.
type Soak struct {
	Hours       float64            `json:"hours"` // length of the undisturbed part
	Servers     int                `json:"simulatedServers"`
	Real        int                `json:"realServers"`
	Viewers     int                `json:"viewers"`
	Before      map[string]float64 `json:"objectsBefore"`
	Cycles      []Cycle            `json:"cycles"`
	Checkpoints []Checkpoint       `json:"checkpoints"`
	Trends      []Trend            `json:"trends"`
	Faults      []Fault            `json:"faults,omitempty"`
	Leftovers   []string           `json:"leftovers,omitempty"`

	started time.Time
}

// problems lists everything that makes the run fail.
func (k *Soak) problems() []string {
	var out []string
	for _, c := range k.Cycles {
		for _, p := range c.Problems {
			out = append(out, fmt.Sprintf("cycle %d: %s", c.Number, p))
		}
	}
	for _, t := range k.Trends {
		if t.Verdict == verdictGrowing {
			out = append(out, fmt.Sprintf("%s keeps growing: %s to %s, %s per hour", t.Name, f1(t.First), f1(t.Last), f2(t.PerHour)))
		}
	}
	for _, f := range k.Faults {
		for _, p := range f.Problems {
			out = append(out, fmt.Sprintf("%s: %s", f.Name, p))
		}
	}
	for _, l := range k.Leftovers {
		out = append(out, "left after deleting everything: "+l)
	}
	return out
}

// runSoak holds a constant load with servers and connections coming and going,
// compares the idle readings after each cycle, and then restarts components.
func (b *bench) runSoak(ctx context.Context) error {
	k := &Soak{Servers: b.cfg.soakServers, Real: b.cfg.realServers, Viewers: b.cfg.viewers, Before: map[string]float64{}}
	b.result.Soak = k
	b.describe(ctx)
	progress("counting the stored objects")
	before, err := b.settledCounts(ctx)
	if err != nil {
		return err
	}
	k.Before = before
	if err := b.c.ensureBase(ctx); err != nil {
		return err
	}
	if b.viewers, err = createViewers(ctx, b.admin, b.cfg.apiURL, b.cfg.viewers); err != nil {
		return err
	}
	if err := b.c.createRealServers(ctx, b.cfg.realServers); err != nil {
		return err
	}
	up := Step{N: b.cfg.soakServers}
	if err := b.bringUp(ctx, 0, &up); err != nil {
		return fmt.Errorf("bring-up: %w: %v", err, up.Errors)
	}
	if err := b.waitReal(ctx); err != nil {
		return err
	}
	_, starts, err := b.readOnce(ctx)
	if err != nil {
		return fmt.Errorf("first reading: %w", err)
	}
	b.lastStarts = starts
	k.started = time.Now()
	for n := 1; time.Since(k.started)+b.cfg.soakCycle <= b.cfg.soak+time.Minute; n++ {
		if err := b.soakCycle(ctx, n); err != nil {
			return err
		}
		k.Hours = time.Since(k.started).Hours()
		k.Trends = trends(k.Checkpoints)
		b.save()
	}
	if b.cfg.skipRestart {
		return nil
	}
	return b.faults(ctx)
}

func (b *bench) waitReal(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, lifecycleTimeout)
	defer cancel()
	if err := waitFor(ctx, time.Second, func() bool {
		for i := range b.cfg.realServers {
			if !b.tr.runningNow(realServerName(i)) {
				return false
			}
		}
		return true
	}); err != nil {
		return fmt.Errorf("servers with a real agent are not Running (%v): %w", b.tr.stuckReasons(), err)
	}
	return nil
}

func (b *bench) soakCycle(ctx context.Context, n int) error {
	k := b.result.Soak
	k.Cycles = append(k.Cycles, Cycle{Number: n})
	c := &k.Cycles[len(k.Cycles)-1]
	for _, s := range append([]*apiSession{b.admin}, b.viewers...) {
		var err error
		for range 6 {
			if err = s.refresh(ctx); err == nil || !pause(ctx, 20*time.Second) {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("sign in again: %w", err)
		}
	}
	progress("cycle %d: load", n)
	var w series
	scrape := func() { w.add(b.c.scrapeComponent(ctx, b.cfg.systemNamespace, operatorComp)) }
	scrape()
	b.hb.take()
	rec, count := newRecorder(b.cfg.soakServers+b.cfg.realServers), newSessionCounter()
	stopLoad := startLoad(ctx, b.viewers, rec, b.cfg.namespace, b.cfg.soakServers)
	stopSessions := b.startSessions(ctx, count)
	b.churn(ctx, c, time.Now().Add(b.cfg.soakCycle-b.cfg.soakQuiet))
	stopSessions()
	stopLoad()
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("interrupted in cycle %d: %w", n, err)
	}
	c.Heartbeats, c.Sessions = b.hb.take(), count.list()
	routes, fleet := rec.snapshot()
	c.Routes = routes
	b.judgeLoad(c, fleet)

	progress("cycle %d: quiet", n)
	cp, err := b.checkpoint(ctx, n)
	if err != nil {
		if ctx.Err() != nil {
			return err
		}
		c.problem("%v", err)
		return nil
	}
	scrape()
	if w.failures > 0 {
		c.problem("the operator could not be read: %s", w.lastErr)
	}
	for _, v := range sumBy(counterDeltas(w.scrapes), "controller_runtime_reconcile_errors_total", byLabel("controller")) {
		c.ReconcileErrors += v
	}
	for _, name := range restarted(Checkpoint{Starts: b.lastStarts}, cp) {
		c.problem("%s restarted by itself", name)
	}
	b.lastStarts = cp.Starts
	if h := b.hb.take(); h.Errors > 0 || h.Late > 0 {
		c.problem("simulated heartbeats while quiet: %d errors, %d late %s", h.Errors, h.Late, h.LastError)
	}
	for _, p := range b.serverProblems(ctx) {
		c.problem("%s", p)
	}
	k.Checkpoints = append(k.Checkpoints, cp)
	return nil
}

func (b *bench) judgeLoad(c *Cycle, fleet FleetCheck) {
	if h := c.Heartbeats; h.Errors > 0 || h.Late > 0 {
		c.problem("simulated heartbeats: %d errors, %d late %s", h.Errors, h.Late, h.LastError)
	}
	for _, s := range c.Sessions {
		if s.Failed > 0 {
			c.problem("%s: %d of %d failed, last: %s", s.Kind, s.Failed, s.Count, s.LastError)
		}
	}
	for _, r := range c.Routes {
		if r.Errors > 0 || len(r.Non2xx) > 0 {
			c.problem("%s: %d errors, non-2xx %s", r.Route, r.Errors, codes(r.Non2xx))
		}
	}
	if fleet.Checked > 0 && (fleet.Partial || fleet.MinItems < fleet.Expected) {
		c.problem("the server list had %d of %d servers, partial %t", fleet.MinItems, fleet.Expected, fleet.Partial)
	}
}

// churn creates and deletes a server, then stops and starts one, until the
// deadline. An operation that has begun is always finished, and a failed one
// does not end the load.
func (b *bench) churn(ctx context.Context, c *Cycle, until time.Time) {
	for i := c.Number; time.Now().Before(until) && ctx.Err() == nil; i++ {
		id := fmt.Sprintf("x%04d", b.extra)
		b.extra++
		created, deleted, err := b.singleOp(ctx, id, "sb-"+id)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			c.problem("create and delete sb-%s: %s", id, firstLine(err))
		default:
			c.CreateSeconds = append(c.CreateSeconds, created.Seconds())
			c.DeleteSeconds = append(c.DeleteSeconds, deleted.Seconds())
		}
		if !time.Now().Before(until) {
			return
		}
		name := serverName(i % b.cfg.soakServers)
		stopped, started, err := b.stopStart(ctx, name)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			c.problem("stop and start %s: %s", name, firstLine(err))
			// Do not leave it stopped for the rest of the run.
			if err := b.press(ctx, name, "start"); err != nil {
				c.problem("start %s again: %s", name, firstLine(err))
			}
			pause(ctx, 10*time.Second)
		default:
			c.StopSeconds = append(c.StopSeconds, stopped.Seconds())
			c.StartSeconds = append(c.StartSeconds, started.Seconds())
		}
	}
}

// press uses one of the dashboard's buttons.
func (b *bench) press(ctx context.Context, name, action string) error {
	status, body, _, err := b.admin.do(ctx, http.MethodPost,
		"/servers/"+name+":"+action+"?namespace="+url.QueryEscape(b.cfg.namespace), nil)
	if err != nil {
		return err
	}
	if status < 200 || status > 299 {
		return fmt.Errorf("%s: status %d: %s", action, status, body)
	}
	return nil
}

func (b *bench) stopStart(ctx context.Context, name string) (stopped, started time.Duration, err error) {
	ctx, cancel := context.WithTimeout(ctx, lifecycleTimeout)
	defer cancel()
	begin := time.Now()
	if err := b.press(ctx, name, "stop"); err != nil {
		return 0, 0, err
	}
	if err := waitFor(ctx, 200*time.Millisecond, func() bool { return !b.tr.podExists(name) && b.tr.stopped(name) }); err != nil {
		return 0, 0, fmt.Errorf("wait for stop: %w", err)
	}
	stopped = time.Since(begin)
	begin = time.Now()
	if err := b.press(ctx, name, "start"); err != nil {
		return stopped, 0, err
	}
	if err := waitFor(ctx, 200*time.Millisecond, func() bool { return b.tr.podExists(name) && b.tr.runningNow(name) }); err != nil {
		return stopped, 0, fmt.Errorf("wait for start: %w", err)
	}
	return stopped, time.Since(begin), nil
}

// restarted names the processes whose start time changed.
func restarted(before, after Checkpoint) []string {
	var out []string
	for name, start := range after.Starts {
		if old, ok := before.Starts[name]; ok && old != start {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// trends judges every reading that all checkpoints have, processes first.
func trends(cps []Checkpoint) []Trend {
	if len(cps) == 0 {
		return nil
	}
	var out []Trend
	for name := range cps[0].Values {
		hours, values := make([]float64, 0, len(cps)), make([]float64, 0, len(cps))
		for _, cp := range cps {
			if v, ok := cp.Values[name]; ok {
				hours, values = append(hours, cp.Hours), append(values, v)
			}
		}
		if len(values) == len(cps) {
			out = append(out, judge(name, hours, values, limitFor(name)))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// checkLeftovers compares the stored objects with those from before the run.
// settledCounts reads how many objects of each kind the cluster stores, once
// the counts have stopped moving. The API server refreshes each count on its
// own schedule, about once a minute, and what the installation just created
// can take two refreshes to show: a count read too early is too low, and
// everything above it would later be reported as left behind.
func (b *bench) settledCounts(ctx context.Context) (map[string]float64, error) {
	var last map[string]float64
	same := 0
	for range countReads {
		if !pause(ctx, countRefresh) {
			return nil, ctx.Err()
		}
		samples, err := b.c.scrapeAPIServer(ctx)
		if err != nil {
			return nil, err
		}
		now := map[string]float64{}
		objectReadings(samples, now)
		if maps.Equal(now, last) {
			same++
		} else {
			same = 0
		}
		last = now
		if same == countSettled {
			break
		}
	}
	return last, nil
}

func (b *bench) checkLeftovers(ctx context.Context) {
	k := b.result.Soak
	progress("checking for leftovers")
	left := []string{"could not be checked"}
	checked := false
	ctx, cancel := context.WithTimeout(ctx, lifecycleTimeout)
	defer cancel()
	// The API server refreshes these counts about once a minute.
	_ = waitFor(ctx, 20*time.Second, func() bool {
		samples, err := b.c.scrapeAPIServer(ctx)
		if err != nil {
			// A list from an earlier read says more than the error of a later one.
			if !checked {
				left = []string{"could not be checked: " + firstLine(err)}
			}
			return false
		}
		checked = true
		after := map[string]float64{}
		objectReadings(samples, after)
		left = leftovers(k.Before, after)
		return len(left) == 0
	})
	k.Leftovers = left
}

func leftovers(before, after map[string]float64) []string {
	var out []string
	for name, n := range after {
		if n > before[name] {
			out = append(out, fmt.Sprintf("%s %.0f, was %.0f", name, n, before[name]))
		}
	}
	slices.Sort(out)
	return out
}
