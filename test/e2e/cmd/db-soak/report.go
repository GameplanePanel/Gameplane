package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// afterKill is how long after a loss of the main copy a failed request counts
// as caused by it. Later failures count as failures of steady use.
const afterKill = 2 * time.Minute

// Limits of a passing run.
const (
	// maxOutage is the longest a loss of the main copy may keep writes failing.
	maxOutage = 90 * time.Second
	// steadyFailureSlack is how many more failed requests of steady use the
	// last third of the run may show than the first third.
	steadyFailureSlack = 2
	// minConfirmed is the share, in percent, of the writes that the panel
	// must confirm. A loss every 30 minutes that keeps writes failing for 90
	// seconds costs 5 percent.
	minConfirmed = 90
	// maxSteadyFailed is the share, in percent, of all requests that may fail
	// in steady use. The comparison of the thirds does not see failures that
	// are spread evenly or that fall in the middle of the run.
	maxSteadyFailed = 1
	// connectionSlack is how many more open connections the last third of the
	// run may hold than the first third, on the median reading.
	connectionSlack = 3
)

// hour holds the requests of one hour of the run.
type hour struct {
	Requests       int `json:"requests"`
	Failed         int `json:"failed"`
	FailedInSteady int `json:"failedInSteadyUse"`
}

// kill is one loss of the main copy.
type kill struct {
	At  time.Time `json:"at"`
	Pod string    `json:"pod"`
	// OutageSeconds is the time from the start of the first write that failed
	// after the loss to the end of the first write that worked after the last
	// failed one. While no write has worked again it runs to the end of the
	// last failed one.
	OutageSeconds float64 `json:"outageSeconds"`
	FailedWrites  int     `json:"failedWrites"`
	// ConfirmedBefore is the number of confirmed writes of the run when the
	// loss started, and ConfirmedAfter the number confirmed after it, up to
	// the next loss or the end of the run.
	ConfirmedBefore int `json:"confirmedWritesBefore"`
	ConfirmedAfter  int `json:"confirmedWritesAfter"`
	// CopiesBack is false when the copies were not all ready again before the
	// next loss or the end of the run.
	CopiesBack bool `json:"copiesBack"`

	firstFail time.Time
	// failing is true from a failed write to the next one that works.
	failing bool
}

// failed notes a write that began at started and failed at now.
func (k *kill) failed(started, now time.Time) {
	if k.firstFail.IsZero() {
		k.firstFail = started
	}
	k.failing = true
	k.FailedWrites++
	k.OutageSeconds = now.Sub(k.firstFail).Seconds()
}

// succeeded notes a write that worked at now.
func (k *kill) succeeded(now time.Time) {
	k.ConfirmedAfter++
	if k.failing {
		k.failing = false
		k.OutageSeconds = now.Sub(k.firstFail).Seconds()
	}
}

// result is everything the run measured.
type result struct {
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
	Planned  string    `json:"plannedDuration"`
	Finished bool      `json:"finished"`
	Copies   int       `json:"copies"`
	// PanelImages names the images the API Pods ran at the start, by digest.
	PanelImages  []string `json:"panelImages"`
	Logins       int      `json:"logins"`
	FailedLogins int      `json:"failedLogins"`
	// PlannedWrites is the number of writes the run sends when none is slow.
	PlannedWrites   int      `json:"plannedWrites"`
	Writes          int      `json:"writes"`
	ConfirmedWrites int      `json:"confirmedWrites"`
	LostWrites      []string `json:"lostWrites"`
	Checks          int      `json:"checksOfConfirmedWrites"`
	FailedChecks    int      `json:"failedChecks"`
	Hours           []hour   `json:"hours"`
	Kills           []*kill  `json:"kills"`
	FailedKills     int      `json:"failedKills"`
	Connections     []int    `json:"openConnections"`
	FailedReadings  int      `json:"failedReadingsOfOpenConnections"`
	APIRestarts     int      `json:"apiRestarts"`
}

func (r *result) json() (string, error) {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode the result: %w", err)
	}
	return string(raw), nil
}

// thirds returns the sum of f over the first and over the last third of n
// items. With fewer than three items both are zero.
func thirds(n int, f func(i int) int) (first, last int) {
	size := n / 3
	for i := range size {
		first += f(i)
		last += f(n - 1 - i)
	}
	return first, last
}

func median(values []int) int {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]int(nil), values...)
	sort.Ints(sorted)
	return sorted[len(sorted)/2]
}

// connectionMedians returns the median reading of the first and of the last
// third of the run.
func (r *result) connectionMedians() (first, last int) {
	size := len(r.Connections) / 3
	if size == 0 {
		return 0, 0
	}
	return median(r.Connections[:size]), median(r.Connections[len(r.Connections)-size:])
}

func (r *result) totals() (requests, failed, steady int) {
	for _, h := range r.Hours {
		requests += h.Requests
		failed += h.Failed
		steady += h.FailedInSteady
	}
	return requests, failed, steady
}

func (r *result) longestOutage() time.Duration {
	var longest float64
	for _, k := range r.Kills {
		longest = max(longest, k.OutageSeconds)
	}
	return time.Duration(longest * float64(time.Second))
}

// problems lists what keeps the run from passing. An empty list is a pass.
func (r *result) problems() []string {
	var out []string
	if !r.Finished {
		out = append(out, "the run stopped before its planned end")
	}
	if len(r.LostWrites) > 0 {
		out = append(out, fmt.Sprintf("%d confirmed write(s) are gone", len(r.LostWrites)))
	}
	// A run without writes has nothing to lose, so it proves nothing. Slow
	// writes hold the next ones back, so the planned number counts too: a
	// panel that answers slowly all day must not pass on a few writes.
	if wanted := max(r.Writes, r.PlannedWrites); r.ConfirmedWrites == 0 || r.ConfirmedWrites*100 < wanted*minConfirmed {
		out = append(out, fmt.Sprintf("the panel confirmed only %d of %d writes (%d planned), fewer than %d percent", r.ConfirmedWrites, r.Writes, r.PlannedWrites, minConfirmed))
	}
	if r.Checks == 0 || r.FailedChecks > 0 {
		out = append(out, fmt.Sprintf("%d of %d checks of the confirmed writes could not read the panel", r.FailedChecks, r.Checks+r.FailedChecks))
	}
	first, last := thirds(len(r.Hours), func(i int) int { return r.Hours[i].FailedInSteady })
	if last > first+steadyFailureSlack {
		out = append(out, fmt.Sprintf("failed requests of steady use grew from %d in the first third to %d in the last third", first, last))
	}
	if requests, _, steady := r.totals(); steady*100 > requests*maxSteadyFailed {
		out = append(out, fmt.Sprintf("%d of %d requests failed in steady use, more than %d percent", steady, requests, maxSteadyFailed))
	}
	firstConns, lastConns := r.connectionMedians()
	if len(r.Connections) < 3 || r.FailedReadings >= len(r.Connections) {
		out = append(out, fmt.Sprintf("only %d reading(s) of the API's open database connections, %d failed", len(r.Connections), r.FailedReadings))
	}
	if lastConns > firstConns+connectionSlack {
		out = append(out, fmt.Sprintf("open database connections grew from %d to %d", firstConns, lastConns))
	}
	if len(r.Kills) == 0 || r.FailedKills > 0 {
		out = append(out, fmt.Sprintf("%d loss(es) of the main copy could not be started, %d were", r.FailedKills, len(r.Kills)))
	}
	for _, k := range r.Kills {
		at := k.At.UTC().Format("15:04")
		if k.ConfirmedBefore == 0 {
			out = append(out, fmt.Sprintf("no write was confirmed before the loss at %s", at))
		}
		if k.ConfirmedAfter == 0 || k.failing {
			out = append(out, fmt.Sprintf("writes did not work again after the loss at %s", at))
		}
		if !k.CopiesBack {
			out = append(out, fmt.Sprintf("after the loss at %s the copies were not all ready again in time", at))
		}
	}
	if outage := r.longestOutage(); outage > maxOutage {
		out = append(out, fmt.Sprintf("one loss kept writes failing for %s, more than %s", outage.Round(time.Second), maxOutage))
	}
	if r.APIRestarts > 0 {
		out = append(out, fmt.Sprintf("the API restarted %d time(s)", r.APIRestarts))
	}
	return out
}

// summary is the result in words.
func (r *result) summary() string {
	requests, failed, steady := r.totals()
	firstConns, lastConns := r.connectionMedians()
	var b strings.Builder
	verdict := "PASS"
	problems := r.problems()
	if len(problems) > 0 {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "Database run: %s\n", verdict)
	fmt.Fprintf(&b, "From %s to %s (planned %s), %d database copies.\n",
		r.Started.UTC().Format(time.RFC3339), r.Ended.UTC().Format(time.RFC3339), r.Planned, r.Copies)
	fmt.Fprintf(&b, "Panel image: %s.\n", strings.Join(r.PanelImages, ", "))
	fmt.Fprintf(&b, "Sign-ins: %d, failed %d.\n", r.Logins, r.FailedLogins)
	fmt.Fprintf(&b, "Requests: %d, failed %d, of which %d in steady use (more than %s after a loss).\n", requests, failed, steady, afterKill)
	fmt.Fprintf(&b, "Writes: %d of %d planned, confirmed %d, lost %d, checked %d time(s).\n", r.Writes, r.PlannedWrites, r.ConfirmedWrites, len(r.LostWrites), r.Checks)
	fmt.Fprintf(&b, "Losses of the main copy: %d, longest time without a working write %s.\n", len(r.Kills), r.longestOutage().Round(time.Second))
	fmt.Fprintf(&b, "Open database connections of the API (median): %d in the first third, %d in the last third, from %d reading(s), %d failed.\n", firstConns, lastConns, len(r.Connections), r.FailedReadings)
	fmt.Fprintf(&b, "API restarts: %d.\n", r.APIRestarts)
	for _, p := range problems {
		fmt.Fprintf(&b, "Problem: %s.\n", p)
	}
	return b.String()
}
