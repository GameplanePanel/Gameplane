package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	routeFleetServers = "GET /fleet/servers"
	routeInventory    = "GET /fleet/inventory"
	routeBackups      = "GET /fleet/backups"
	routeServer       = "GET /servers/{name}"
	routeServerEvents = "GET /servers/{name}/events"
	routeList         = "GET /servers"
	routeStream       = "GET /events (first event)"
)

// RouteStats is what one route did during a window.
type RouteStats struct {
	Route     string         `json:"route"`
	Count     int            `json:"count"`
	Errors    int            `json:"errors"`
	Non2xx    map[string]int `json:"non2xx,omitempty"`
	Millis    Dist           `json:"ms"`
	MeanBytes float64        `json:"meanBytes"`
}

// FleetCheck records whether fleet reads returned every server.
type FleetCheck struct {
	Expected int  `json:"expected"`
	MinItems int  `json:"minItems"`
	Checked  int  `json:"checked"`
	Partial  bool `json:"partial"`
}

type routeAcc struct {
	count, errors int
	non2xx        map[string]int
	millis        []float64
	bytes         int64
}

type recorder struct {
	mu     sync.Mutex
	routes map[string]*routeAcc
	fleet  FleetCheck
}

func newRecorder(expected int) *recorder {
	return &recorder{routes: map[string]*routeAcc{}, fleet: FleetCheck{Expected: expected, MinItems: -1}}
}

func (r *recorder) add(route string, status int, took time.Duration, size int, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := r.routes[route]
	if a == nil {
		a = &routeAcc{non2xx: map[string]int{}}
		r.routes[route] = a
	}
	a.count++
	if err != nil {
		a.errors++
		return
	}
	if status < 200 || status > 299 {
		a.non2xx[fmt.Sprint(status)]++
	}
	a.millis = append(a.millis, float64(took.Microseconds())/1000)
	a.bytes += int64(size)
}

// checkFleet counts the benchmark servers in a /fleet/servers reply.
func (r *recorder) checkFleet(body []byte) {
	var out struct {
		Items []struct {
			Target struct {
				Name string `json:"name"`
			} `json:"target"`
		} `json:"items"`
		Partial bool `json:"partial"`
	}
	err := json.Unmarshal(body, &out)
	n := 0
	for _, it := range out.Items {
		if strings.HasPrefix(it.Target.Name, "sb-") {
			n++
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fleet.Checked++
	r.fleet.Partial = r.fleet.Partial || out.Partial || err != nil
	if r.fleet.MinItems < 0 || n < r.fleet.MinItems {
		r.fleet.MinItems = n
	}
}

func (r *recorder) snapshot() ([]RouteStats, FleetCheck) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]RouteStats, 0, len(r.routes))
	for name, a := range r.routes {
		s := RouteStats{Route: name, Count: a.count, Errors: a.errors, Millis: distOf(a.millis)}
		if len(a.non2xx) > 0 {
			s.Non2xx = map[string]int{}
			for k, v := range a.non2xx {
				s.Non2xx[k] = v
			}
		}
		if len(a.millis) > 0 {
			s.MeanBytes = float64(a.bytes) / float64(len(a.millis))
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Route < out[j].Route })
	return out, r.fleet
}

// probe performs one GET and records it.
func probe(ctx context.Context, s *apiSession, rec *recorder, route, path string) {
	start := time.Now()
	status, body, _, err := s.do(ctx, http.MethodGet, path, nil)
	if ctx.Err() != nil {
		return
	}
	rec.add(route, status, time.Since(start), len(body), err)
	if route == routeFleetServers && err == nil && status == http.StatusOK {
		rec.checkFleet(body)
	}
}

// every calls fn once at a random offset and then on each interval.
func every(ctx context.Context, interval time.Duration, fn func()) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(jitter(min(interval, 5*time.Second))):
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for ctx.Err() == nil {
		fn()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// stream holds one SSE connection open, reconnecting if it drops. The
// recorded time is the time to the first event: the API sends no headers before it.
func stream(ctx context.Context, s *apiSession, rec *recorder, namespace string) {
	for ctx.Err() == nil {
		streamOnce(ctx, s, rec, namespace)
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

func streamOnce(ctx context.Context, s *apiSession, rec *recorder, namespace string) {
	start := time.Now()
	req, err := s.request(ctx, http.MethodGet, "/events?namespace="+namespace, nil)
	if err != nil {
		rec.add(routeStream, 0, time.Since(start), 0, err)
		return
	}
	resp, err := s.hc.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			rec.add(routeStream, 0, time.Since(start), 0, err)
		}
		return
	}
	defer func() { _ = resp.Body.Close() }()
	rec.add(routeStream, resp.StatusCode, time.Since(start), 0, nil)
	// The read ends when the server drops the stream or ctx is cancelled.
	_, _ = io.Copy(io.Discard, resp.Body)
}

// startLoad simulates the dashboards until the returned stop is called.
func startLoad(ctx context.Context, viewers []*apiSession, rec *recorder, namespace string, servers int) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, s := range viewers {
		one := func() string { return serverName(int(randInt(int64(servers)))) }
		wg.Go(func() {
			every(ctx, 5*time.Second, func() { probe(ctx, s, rec, routeFleetServers, "/fleet/servers") })
		})
		wg.Go(func() {
			every(ctx, 30*time.Second, func() { probe(ctx, s, rec, routeInventory, "/fleet/inventory") })
		})
		wg.Go(func() {
			every(ctx, 30*time.Second, func() { probe(ctx, s, rec, routeBackups, "/fleet/backups") })
		})
		wg.Go(func() {
			every(ctx, 5*time.Second, func() {
				probe(ctx, s, rec, routeServer, "/servers/"+one()+"?namespace="+namespace)
			})
		})
		wg.Go(func() {
			every(ctx, 30*time.Second, func() {
				probe(ctx, s, rec, routeServerEvents, "/servers/"+one()+"/events?namespace="+namespace)
			})
		})
		wg.Go(func() { stream(ctx, s, rec, namespace) })
	}
	return func() {
		cancel()
		wg.Wait()
	}
}
