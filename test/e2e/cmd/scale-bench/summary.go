package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
)

// ProcessStats is the resource use of one component during a window.
type ProcessStats struct {
	CPUCores    float64 `json:"cpuCores"`
	MaxRSSBytes float64 `json:"maxRSSBytes"`
	MaxHeap     float64 `json:"maxHeapInUseBytes"`
}

// ControllerStats describes one controller and its workqueue.
type ControllerStats struct {
	Name           string  `json:"name"`
	ReconcilesPerS float64 `json:"reconcilesPerSecond"`
	MeanMillis     float64 `json:"meanMs"`
	P95Millis      float64 `json:"p95Ms"`
	Errors         float64 `json:"errors"`
	MaxDepth       float64 `json:"maxQueueDepth"`
	// QueueP95Bound is the bucket bound the 95th percentile stays under. The
	// workqueue buckets are powers of ten. Beyond the last one it is -1.
	QueueP95Bound float64 `json:"queueWaitP95BelowSeconds"`
	BusyShare     float64 `json:"busyShare"`
}

// Rate is a named requests-per-second value.
type Rate struct {
	Name      string  `json:"name"`
	PerSecond float64 `json:"perSecond"`
}

// MetricsStats is everything derived from the scrapes of one window.
type MetricsStats struct {
	Operator          ProcessStats      `json:"operator"`
	API               ProcessStats      `json:"api"`
	APIServer         ProcessStats      `json:"apiserver"`
	Controllers       []ControllerStats `json:"controllers"`
	OperatorClient    []Rate            `json:"operatorRequestsByMethod"`
	APIServerRequests []Rate            `json:"apiserverTopRequests"`
	GameServerObjects float64           `json:"gameserverObjects"`
}

// gaugeMax is the largest value of a gauge over the scrapes, per group,
// adding series of the same group within one scrape.
func gaugeMax(s series, name string, group func(map[string]string) string) map[string]float64 {
	out := map[string]float64{}
	for _, scrape := range s.scrapes {
		for g, v := range sumBy(scrape, name, group) {
			out[g] = max(out[g], v)
		}
	}
	return out
}

func byLabel(name string) func(map[string]string) string {
	return func(l map[string]string) string { return l[name] }
}

func queueName(l map[string]string) string {
	if n := l["name"]; n != "" {
		return n
	}
	return l["controller"]
}

func all(map[string]string) string { return "" }

func perSecond(v, elapsed float64) float64 {
	if elapsed <= 0 {
		return 0
	}
	return v / elapsed
}

func processStats(s series) ProcessStats {
	deltas := counterDeltas(s.scrapes)
	out := ProcessStats{CPUCores: perSecond(sumBy(deltas, "process_cpu_seconds_total", all)[""], s.elapsed())}
	// Memory is the largest single pod, not the sum of replicas.
	for _, v := range gaugeMax(s, "process_resident_memory_bytes", byLabel("pod")) {
		out.MaxRSSBytes = max(out.MaxRSSBytes, v)
	}
	for _, v := range gaugeMax(s, "go_memstats_heap_inuse_bytes", byLabel("pod")) {
		out.MaxHeap = max(out.MaxHeap, v)
	}
	return out
}

func controllerStats(s series) []ControllerStats {
	deltas, el := counterDeltas(s.scrapes), s.elapsed()
	ctl := byLabel("controller")
	const rt = "controller_runtime_reconcile_time_seconds"
	counts := sumBy(deltas, rt+"_count", ctl)
	sums := sumBy(deltas, rt+"_sum", ctl)
	errs := sumBy(deltas, "controller_runtime_reconcile_errors_total", ctl)
	hist := histogramBuckets(deltas, rt, ctl)
	queue := histogramBuckets(deltas, "workqueue_queue_duration_seconds", queueName)
	depth := gaugeMax(s, "workqueue_depth", queueName)
	names := map[string]bool{}
	for n := range counts {
		names[n] = true
	}
	for n := range depth {
		names[n] = true
	}
	out := make([]ControllerStats, 0, len(names))
	for n := range names {
		c := ControllerStats{
			Name: n, ReconcilesPerS: perSecond(counts[n], el), Errors: errs[n],
			MaxDepth: depth[n], BusyShare: perSecond(sums[n], el),
		}
		if counts[n] > 0 {
			c.MeanMillis = sums[n] / counts[n] * 1000
		}
		if v, ok := histogramQuantile(0.95, hist[n]); ok {
			c.P95Millis = v * 1000
		}
		if v, ok := histogramBound(0.95, queue[n]); ok {
			c.QueueP95Bound = v
			if math.IsInf(v, 1) {
				c.QueueP95Bound = -1
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// topRates turns grouped counts into rates, largest first.
func topRates(counts map[string]float64, elapsed float64, limit int) []Rate {
	out := make([]Rate, 0, len(counts))
	for name, v := range counts {
		if v > 0 {
			out = append(out, Rate{Name: name, PerSecond: perSecond(v, elapsed)})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PerSecond != out[j].PerSecond {
			return out[i].PerSecond > out[j].PerSecond
		}
		return out[i].Name < out[j].Name
	})
	return out[:min(limit, len(out))]
}

func gameServerObjects(s series) float64 {
	var out float64
	for _, scrape := range slices.Backward(s.scrapes) {
		for _, m := range scrape {
			isCount := m.Name == "apiserver_storage_objects" || m.Name == "apiserver_resource_objects"
			if isCount && strings.HasPrefix(m.Labels["resource"], "gameservers") {
				out = max(out, m.Value)
			}
		}
		if out > 0 {
			break
		}
	}
	return out
}

func summarize(w windowData) MetricsStats {
	return MetricsStats{
		Operator:    processStats(w.operator),
		API:         processStats(w.api),
		APIServer:   processStats(w.apiserver),
		Controllers: controllerStats(w.operator),
		OperatorClient: topRates(sumBy(counterDeltas(w.operator.scrapes), "rest_client_requests_total",
			byLabel("method")), w.operator.elapsed(), 10),
		APIServerRequests: topRates(sumBy(counterDeltas(w.apiserver.scrapes), "apiserver_request_total",
			func(l map[string]string) string {
				res := l["resource"]
				if sub := l["subresource"]; sub != "" {
					res += "/" + sub
				}
				return l["verb"] + " " + res
			}), w.apiserver.elapsed(), 10),
		GameServerObjects: gameServerObjects(w.apiserver),
	}
}

// scrapeProblems lists targets whose metrics are missing or incomplete.
func scrapeProblems(w windowData) []string {
	var out []string
	for _, t := range []struct {
		name string
		s    series
	}{{"operator", w.operator}, {"api", w.api}, {"apiserver", w.apiserver}} {
		if t.s.failures > 0 {
			out = append(out, fmt.Sprintf("%s: %d scrapes failed: %s", t.name, t.s.failures, t.s.lastErr))
		}
		if len(t.s.scrapes) < 2 {
			out = append(out, t.name+": fewer than two scrapes, its figures are not valid")
		}
	}
	return out
}
