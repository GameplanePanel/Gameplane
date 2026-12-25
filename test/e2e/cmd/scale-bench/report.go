package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// BringUp is the growth phase of a step.
type BringUp struct {
	Requested        int           `json:"requested"`
	Running          int           `json:"running"`
	WallSeconds      float64       `json:"wallSeconds"`
	ServersPerSecond float64       `json:"serversPerSecond"`
	Metrics          *MetricsStats `json:"metrics,omitempty"`
	ToPodReady       Dist          `json:"secondsToPodReady"`
	ToRunning        Dist          `json:"secondsToRunning"`
}

// SingleOps is the create/delete probe at size N.
type SingleOps struct {
	Create Dist `json:"createToRunningSeconds"`
	Delete Dist `json:"deleteToGoneSeconds"`
}

// Restart is the operator restart at size N.
type Restart struct {
	ReadySeconds float64 `json:"readySeconds"`
	DrainSeconds float64 `json:"drainSeconds"`
	PeakRSSBytes float64 `json:"peakRSSBytes"`
	Drained      bool    `json:"drained"`
}

// PodState is a control plane pod's restart history.
type PodState struct {
	Pod        string `json:"pod"`
	Restarts   int32  `json:"restarts"`
	LastReason string `json:"lastTerminationReason,omitempty"`
}

// Step is the result for one size.
type Step struct {
	N          int             `json:"n"`
	Failed     bool            `json:"failed"`
	Errors     []string        `json:"errors,omitempty"`
	BringUp    BringUp         `json:"bringUp"`
	Metrics    *MetricsStats   `json:"metrics,omitempty"`
	Heartbeats *HeartbeatStats `json:"heartbeats,omitempty"`
	Routes     []RouteStats    `json:"routes,omitempty"`
	Fleet      *FleetCheck     `json:"fleet,omitempty"`
	SingleOps  *SingleOps      `json:"singleOps,omitempty"`
	Restart    *Restart        `json:"restart,omitempty"`
	Pods       []PodState      `json:"pods,omitempty"`
}

func (s *Step) addError(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	s.Errors = append(s.Errors, msg)
	progress("N=%d problem: %s", s.N, msg)
}

func (s Step) status() string {
	switch {
	case s.Failed:
		return "FAILED"
	case len(s.Errors) > 0:
		return "ERRORS"
	default:
		return "ok"
	}
}

// Deployment describes a control plane deployment under test.
type Deployment struct {
	Name     string            `json:"name"`
	Image    string            `json:"image"`
	Replicas int32             `json:"replicas"`
	Limits   map[string]string `json:"limits,omitempty"`
	Requests map[string]string `json:"requests,omitempty"`
}

// Node is a real (not fake) cluster node.
type Node struct {
	Name   string `json:"name"`
	CPU    string `json:"cpu"`
	Memory string `json:"memory"`
}

// Teardown is the final bulk delete.
type Teardown struct {
	Servers          int     `json:"servers"`
	Seconds          float64 `json:"seconds"`
	ServersPerSecond float64 `json:"serversPerSecond"`
}

// Result is the whole run.
type Result struct {
	Label       string       `json:"label"`
	Date        time.Time    `json:"date"`
	Args        []string     `json:"args"`
	Kubernetes  string       `json:"kubernetesVersion"`
	Nodes       []Node       `json:"nodes"`
	Deployments []Deployment `json:"deployments"`
	Steps       []Step       `json:"steps"`
	Soak        *Soak        `json:"soak,omitempty"`
	Teardown    *Teardown    `json:"teardown,omitempty"`
	Errors      []string     `json:"errors,omitempty"`
}

// redactArgs drops the password file path from the recorded arguments.
func redactArgs(args []string) []string {
	out := make([]string, 0, len(args))
	skip := false
	for _, a := range args {
		if skip {
			skip = false
			continue
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if name == "admin-password-file" {
			skip = !hasValue
			continue
		}
		out = append(out, a)
	}
	return out
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename %s: %w", path, err)
	}
	return nil
}

// write saves result.json and result.md in dir (soak.* for a stability run).
func (r *Result) write(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal result: %w", err)
	}
	name, text := "result", ""
	if r.Soak != nil {
		name, text = "soak", renderSoak(r)
	} else {
		text = renderMarkdown(r)
	}
	if err := writeFileAtomic(filepath.Join(dir, name+".json"), data); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, name+".md"), []byte(text))
}

const (
	mib = 1 << 20

	gameServerController = "gameserver"
)

func table(b *strings.Builder, title string, header []string, rows [][]string) {
	fmt.Fprintf(b, "\n## %s\n\n| %s |\n|%s\n", title, strings.Join(header, " | "), strings.Repeat("---|", len(header)))
	for _, row := range rows {
		for i := range row {
			row[i] = strings.NewReplacer("|", "\\|", "\n", " ").Replace(row[i])
		}
		fmt.Fprintf(b, "| %s |\n", strings.Join(row, " | "))
	}
}

func f1(v float64) string { return fmt.Sprintf("%.1f", v) }
func f2(v float64) string { return fmt.Sprintf("%.2f", v) }

// p95 renders a 95th percentile, or a dash when nothing was measured.
func p95(d Dist) string {
	if d.Count == 0 {
		return "-"
	}
	return f1(d.P95)
}

// queueBound renders a histogram bucket bound in seconds.
func queueBound(v float64) string {
	switch {
	case v < 0:
		return "above the last bucket"
	case v == 0:
		return "-"
	default:
		digits := max(0, int(math.Round(-math.Log10(v))))
		return fmt.Sprintf("under %.*f s", digits, v)
	}
}

func codes(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for i, k := range keys {
		keys[i] = fmt.Sprintf("%s x%d", k, m[k])
	}
	if len(keys) == 0 {
		return "-"
	}
	return strings.Join(keys, ", ")
}

func renderMarkdown(r *Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Scale benchmark: %s\n\n%s, Kubernetes %s\n\n", r.Label, r.Date.Format(time.RFC3339), r.Kubernetes)
	for _, n := range r.Nodes {
		fmt.Fprintf(&b, "- node %s: %s CPU, %s memory\n", n.Name, n.CPU, n.Memory)
	}
	for _, d := range r.Deployments {
		fmt.Fprintf(&b, "- %s: %s, %d replica(s), limits %v\n", d.Name, d.Image, d.Replicas, d.Limits)
	}
	var summary, growth, resources, routes, controllers [][]string
	for _, s := range r.Steps {
		n := fmt.Sprint(s.N)
		u := s.BringUp
		row := []string{n, s.status(), fmt.Sprintf("%d/%d", u.Running, u.Requested), f1(u.WallSeconds),
			f2(u.ServersPerSecond), f1(u.ToPodReady.P95), f1(u.ToRunning.P50), f1(u.ToRunning.P95), f1(u.ToRunning.Max), "-", "-", "-"}
		if o := s.SingleOps; o != nil {
			row[9], row[10] = p95(o.Create), p95(o.Delete)
		}
		if o := s.Restart; o != nil {
			drain := "not drained"
			if o.Drained {
				drain = f1(o.DrainSeconds)
			}
			row[11] = f1(o.ReadySeconds) + " / " + drain
		}
		summary = append(summary, row)
		if m := u.Metrics; m != nil {
			for _, c := range m.Controllers {
				if c.Name == gameServerController {
					growth = append(growth, []string{n, f2(m.Operator.CPUCores), f1(m.Operator.MaxRSSBytes / mib),
						f2(m.APIServer.CPUCores), f2(c.ReconcilesPerS), f1(c.MeanMillis), f1(c.P95Millis),
						fmt.Sprintf("%.0f", c.MaxDepth), f2(c.BusyShare)})
				}
			}
		}
		if m := s.Metrics; m != nil {
			row := []string{n}
			for _, p := range []ProcessStats{m.Operator, m.API, m.APIServer} {
				row = append(row, f2(p.CPUCores), f1(p.MaxRSSBytes/mib))
			}
			hb := "-"
			if h := s.Heartbeats; h != nil {
				hb = fmt.Sprintf("%s ms, %d err, %d late", f1(h.P95Millis), h.Errors, h.Late)
			}
			resources = append(resources, append(row, hb))
			for _, c := range m.Controllers {
				controllers = append(controllers, []string{n, c.Name, f2(c.ReconcilesPerS), f1(c.MeanMillis),
					f1(c.P95Millis), fmt.Sprintf("%.0f", c.Errors), fmt.Sprintf("%.0f", c.MaxDepth),
					queueBound(c.QueueP95Bound), f2(c.BusyShare)})
			}
		}
		for _, t := range s.Routes {
			routes = append(routes, []string{n, t.Route, fmt.Sprint(t.Count), fmt.Sprint(t.Errors), codes(t.Non2xx),
				f1(t.Millis.P50), f1(t.Millis.P95), f1(t.Millis.Max), fmt.Sprintf("%.0f", t.MeanBytes)})
		}
	}
	table(&b, "Summary (seconds)", []string{"N", "status", "running", "wall", "servers/s", "pod ready p95",
		"Running p50", "Running p95", "Running max",
		"single create p95", "single delete p95", "restart ready / drained"}, summary)
	table(&b, "GameServer controller while servers are being added", []string{"N", "operator CPU", "operator MiB",
		"apiserver CPU", "reconciles/s", "mean ms", "p95 ms", "max depth", "busy share"}, growth)
	table(&b, "Resources (steady window)", []string{"N", "operator CPU", "operator MiB", "API CPU", "API MiB",
		"apiserver CPU", "apiserver MiB", "heartbeat p95"}, resources)
	table(&b, "Routes", []string{"N", "route", "count", "errors", "non-2xx", "p50 ms", "p95 ms", "max ms",
		"mean bytes"}, routes)
	table(&b, "Controllers (steady window)", []string{"N", "controller", "reconciles/s", "mean ms", "p95 ms", "errors",
		"max depth", "queue wait p95", "busy share"}, controllers)
	if t := r.Teardown; t != nil {
		fmt.Fprintf(&b, "\n## Teardown\n\n%d servers in %s s (%s servers/s)\n", t.Servers, f1(t.Seconds), f2(t.ServersPerSecond))
	}
	b.WriteString("\n## Problems\n\n")
	problems := append([]string(nil), r.Errors...)
	for _, s := range r.Steps {
		for _, e := range s.Errors {
			problems = append(problems, fmt.Sprintf("N=%d: %s", s.N, e))
		}
	}
	if len(problems) == 0 {
		b.WriteString("None recorded.\n")
	}
	for _, p := range problems {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	return b.String()
}
