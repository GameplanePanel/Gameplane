package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

const (
	metricGoroutines = "goroutines"
	metricOpenFiles  = "open files"
	metricHeap       = "heap MiB"
	metricMemory     = "memory MiB"
	metricQueue      = "queued work"
	objectsPrefix    = "objects: "

	agentMetricsPort = "9090"
	// An agent sends a heartbeat every 20 s.
	staleHeartbeat = time.Minute
)

// limits says how much each kind of reading may rise over a run.
var limits = map[string]Limit{
	metricGoroutines: {Absolute: 10, Share: 0.05},
	metricOpenFiles:  {Absolute: 5, Share: 0.10},
	metricHeap:       {Absolute: 8, Share: 0.15},
	metricMemory:     {Absolute: 20, Share: 0.15},
	metricQueue:      {Absolute: 2, Share: 0},
	objectsPrefix:    {Absolute: 3, Share: 0.02},
}

func limitFor(name string) Limit {
	if strings.HasPrefix(name, objectsPrefix) {
		return limits[objectsPrefix]
	}
	_, metric, _ := strings.Cut(name, " ")
	return limits[metric]
}

// Checkpoint is one set of readings taken while the panel was idle.
type Checkpoint struct {
	Cycle  int                `json:"cycle"`
	Hours  float64            `json:"hours"`
	Values map[string]float64 `json:"values"`
	// Starts holds the start time of each process, to notice restarts.
	Starts map[string]float64 `json:"starts"`
}

// processReadings turns one scrape of one process into named readings.
func processReadings(process string, samples []Sample, into map[string]float64) (start float64) {
	for _, s := range samples {
		switch s.Name {
		case "go_goroutines":
			into[process+" "+metricGoroutines] = s.Value
		case "process_open_fds":
			into[process+" "+metricOpenFiles] = s.Value
		case "go_memstats_heap_inuse_bytes":
			into[process+" "+metricHeap] = s.Value / mib
		case "process_resident_memory_bytes":
			into[process+" "+metricMemory] = s.Value / mib
		case "workqueue_depth":
			into[process+" "+metricQueue] += s.Value
		case "process_start_time_seconds":
			start = s.Value
		}
	}
	return start
}

// objectReadings counts what is stored in the cluster. Events expire by
// themselves after an hour and leases are renewed in place, so neither tells
// anything about leftovers.
func objectReadings(samples []Sample, into map[string]float64) {
	for _, s := range samples {
		if s.Name != "apiserver_resource_objects" && s.Name != "apiserver_storage_objects" {
			continue
		}
		resource := s.Labels["resource"]
		if g := s.Labels["group"]; g != "" {
			resource += "." + g
		}
		if strings.HasPrefix(resource, "events") || strings.HasPrefix(resource, "leases") || s.Value < 0 {
			continue
		}
		into[objectsPrefix+resource] = s.Value
	}
}

// readOnce scrapes every process once.
func (b *bench) readOnce(ctx context.Context) (values, starts map[string]float64, err error) {
	values, starts = map[string]float64{}, map[string]float64{}
	var errs []error
	for _, comp := range []component{operatorComp, apiComp} {
		pods, err := b.c.pods(ctx, b.cfg.systemNamespace, comp)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		i := slices.IndexFunc(pods, func(p corev1.Pod) bool { return podReady(&p) })
		if i < 0 {
			errs = append(errs, fmt.Errorf("no ready %s pod", comp.name))
			continue
		}
		samples, err := b.c.scrapePod(ctx, b.cfg.systemNamespace, pods[i].Name, comp.port)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		starts[comp.name] = processReadings(comp.name, samples, values)
	}
	for i := range b.cfg.realServers {
		name := fmt.Sprintf("agent-%d", i)
		samples, err := b.c.scrapePod(ctx, b.cfg.namespace, realServerName(i)+"-0", agentMetricsPort)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		starts[name] = processReadings(name, samples, values)
	}
	samples, err := b.c.scrapeAPIServer(ctx)
	if err != nil {
		errs = append(errs, err)
	}
	objectReadings(samples, values)
	return values, starts, errors.Join(errs...)
}

// checkpoint waits for the quiet period and keeps the lowest of four readings,
// so that a passing request or garbage waiting for collection does not count.
func (b *bench) checkpoint(ctx context.Context, cycle int) (Checkpoint, error) {
	const reads, gap = 4, 10 * time.Second
	cp := Checkpoint{Cycle: cycle, Values: map[string]float64{}}
	if !pause(ctx, b.cfg.soakQuiet-(reads-1)*gap) {
		return cp, ctx.Err()
	}
	for i := range reads {
		if i > 0 && !pause(ctx, gap) {
			return cp, ctx.Err()
		}
		values, starts, err := b.readOnce(ctx)
		if err != nil {
			return cp, fmt.Errorf("checkpoint %d: %w", cycle, err)
		}
		for name, v := range values {
			if old, ok := cp.Values[name]; ok {
				v = math.Min(v, old)
			}
			cp.Values[name] = v
		}
		cp.Starts = starts
	}
	cp.Hours = time.Since(b.result.Soak.started).Hours()
	return cp, nil
}

// serverProblems lists servers that are not healthy at a checkpoint.
func (b *bench) serverProblems(ctx context.Context) []string {
	var out []string
	for reason, count := range b.tr.stuckReasons() {
		out = append(out, fmt.Sprintf("%d servers not Running, %s", count, reason))
	}
	for i := range b.cfg.realServers {
		name := realServerName(i)
		u, err := b.c.dyn.Resource(serverGVR).Namespace(b.cfg.namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			out = append(out, fmt.Sprintf("read %s: %v", name, err))
			continue
		}
		text, _, _ := unstructured.NestedString(u.Object, "status", "agent", "lastHeartbeat")
		at, err := time.Parse(time.RFC3339, text)
		if err != nil {
			out = append(out, fmt.Sprintf("%s has no valid heartbeat %q", name, text))
		} else if age := time.Since(at); age > staleHeartbeat {
			out = append(out, fmt.Sprintf("last heartbeat of %s is %.0f s old", name, age.Seconds()))
		}
	}
	return out
}
