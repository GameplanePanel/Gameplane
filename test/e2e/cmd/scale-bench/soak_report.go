package main

import (
	"fmt"
	"strings"
	"time"
)

func renderSoak(r *Result) string {
	k := r.Soak
	var b strings.Builder
	problems := append(append([]string(nil), r.Errors...), k.problems()...)
	verdict := "no problems found"
	if len(problems) > 0 {
		verdict = fmt.Sprintf("%d problems", len(problems))
	}
	fmt.Fprintf(&b, "# Stability run: %s\n\n**%s** after %s hours and %d cycles.\n\n", r.Label, verdict, f1(k.Hours), len(k.Cycles))
	fmt.Fprintf(&b, "%s, Kubernetes %s. %d simulated servers, %d with a real agent, %d dashboard users.\n\n",
		r.Date.Format(time.RFC3339), r.Kubernetes, k.Servers, k.Real, k.Viewers)
	for _, n := range r.Nodes {
		fmt.Fprintf(&b, "- node %s: %s CPU, %s memory\n", n.Name, n.CPU, n.Memory)
	}
	for _, d := range r.Deployments {
		fmt.Fprintf(&b, "- %s: %s, %d replica(s), limits %v\n", d.Name, d.Image, d.Replicas, d.Limits)
	}
	b.WriteString("\n## Problems\n\n")
	if len(problems) == 0 {
		b.WriteString("None recorded.\n")
	}
	for _, p := range problems {
		fmt.Fprintf(&b, "- %s\n", p)
	}

	var processes, objects [][]string
	for _, t := range k.Trends {
		row := []string{t.Name, f1(t.First), f1(t.Last), f1(t.Max), f2(t.PerHour), t.Verdict}
		if strings.HasPrefix(t.Name, objectsPrefix) {
			// A whole cluster has dozens of kinds; show those that changed.
			if t.First != t.Last || t.Verdict == verdictGrowing {
				objects = append(objects, row)
			}
			continue
		}
		processes = append(processes, row)
	}
	header := []string{"idle reading", "first after warm-up", "last", "highest", "per hour", "verdict"}
	table(&b, "Processes while idle", header, processes)
	if len(objects) > 0 {
		table(&b, "Stored objects that changed", header, objects)
	}

	total := newSessionCounter()
	var cycles [][]string
	var creates, deletes, stops, starts []float64
	for _, c := range k.Cycles {
		sessions, requests := 0, 0
		for _, s := range c.Sessions {
			sessions += s.Count
			total.merge(s)
		}
		for _, t := range c.Routes {
			requests += t.Count
		}
		creates, deletes = append(creates, c.CreateSeconds...), append(deletes, c.DeleteSeconds...)
		stops, starts = append(stops, c.StopSeconds...), append(starts, c.StartSeconds...)
		cycles = append(cycles, []string{fmt.Sprint(c.Number), fmt.Sprint(sessions), fmt.Sprint(requests),
			fmt.Sprint(len(c.CreateSeconds)), fmt.Sprint(len(c.StartSeconds)), p95(distOf(c.CreateSeconds)),
			p95(distOf(c.StartSeconds)), fmt.Sprintf("%.0f", c.ReconcileErrors), fmt.Sprint(len(c.Problems))})
	}
	var work [][]string
	for _, s := range total.list() {
		work = append(work, []string{s.Kind, fmt.Sprint(s.Count), fmt.Sprint(s.Failed), "-", "-"})
	}
	for _, op := range []struct {
		name   string
		values []float64
	}{{"server created", creates}, {"server deleted", deletes}, {"server stopped", stops}, {"server started", starts}} {
		d := distOf(op.values)
		work = append(work, []string{op.name, fmt.Sprint(d.Count), "-", f1(d.P50), f1(d.Max)})
	}
	table(&b, "Work done", []string{"what", "times", "failed", "median s", "longest s"}, work)
	table(&b, "Cycles", []string{"cycle", "connections", "requests", "created", "stopped and started", "create p95 s",
		"start p95 s", "reconcile errors", "problems"}, cycles)

	if len(k.Faults) > 0 {
		var faults [][]string
		for _, f := range k.Faults {
			result := "ok"
			if len(f.Problems) > 0 {
				result = "PROBLEM"
			}
			faults = append(faults, []string{f.Name, f1(f.DashboardSeconds), f1(f.SettledSeconds), f1(f.CreateSeconds),
				dashIfEmpty(strings.Join(f.Restarted, ", ")), fmt.Sprint(f.RevivedPods), result})
		}
		table(&b, "Recovery from restarts (seconds)", []string{"restart", "dashboard back", "all settled",
			"new server afterwards", "processes that restarted", "simulated pods re-marked ready", "result"}, faults)
	}
	return b.String()
}

// merge adds the counts of s.
func (c *sessionCounter) merge(s SessionStats) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stats[s.Kind]
	if st == nil {
		st = &SessionStats{Kind: s.Kind}
		c.stats[s.Kind] = st
	}
	st.Count += s.Count
	st.Failed += s.Failed
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
