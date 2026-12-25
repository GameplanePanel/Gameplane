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
	// OutageSeconds is the longest time without a working write after the
	// loss: from the start of the first write that failed to the end of the
	// first one that worked again. Writes that fail again later are another
	// interruption, counted on its own. While no write has worked again an
	// interruption runs to the end of the last failed write.
	OutageSeconds float64 `json:"outageSeconds"`
	// Interruptions is the number of such times, and FailingSeconds the sum
	// of their lengths.
	Interruptions  int     `json:"interruptions"`
	FailingSeconds float64 `json:"failingSeconds"`
	FailedWrites   int     `json:"failedWrites"`
	// Confirming is the number of copies that confirmed each change when the
	// loss started, by the main copy's own count; -1 with one copy, which
	// has none.
	Confirming int `json:"confirmingCopiesBefore"`
	// ConfirmedBefore is the number of confirmed writes of the run when the
	// loss started, and ConfirmedAfter the number confirmed after it, up to
	// the next loss or the end of the run.
	ConfirmedBefore int `json:"confirmedWritesBefore"`
	ConfirmedAfter  int `json:"confirmedWritesAfter"`
	// CopiesBack is false when the copies were not all ready again before the
	// next loss or the end of the run.
	CopiesBack bool `json:"copiesBack"`

	// firstFail is the start of the interruption that runs now, and closed
	// the sum of those that are over.
	firstFail time.Time
	closed    float64
	// failing is true from a failed write to the next one that works.
	failing bool
}

// failed notes a write that began at started and failed at now.
func (k *kill) failed(started, now time.Time) {
	if !k.failing {
		k.firstFail = started
		k.failing = true
		k.Interruptions++
	}
	k.FailedWrites++
	k.measure(now)
}

// succeeded notes a write that worked at now. It ends the interruption that
// runs, so that the next failed write starts another one.
func (k *kill) succeeded(now time.Time) {
	k.ConfirmedAfter++
	if k.failing {
		k.measure(now)
		k.closed = k.FailingSeconds
		k.failing = false
	}
}

// measure sets the lengths with the running interruption ending at now.
func (k *kill) measure(now time.Time) {
	current := now.Sub(k.firstFail).Seconds()
	k.OutageSeconds = max(k.OutageSeconds, current)
	k.FailingSeconds = k.closed + current
}

// What the write at the end of the run came to.
const (
	endWriteReadBack    = "confirmed and read back"
	endWriteNotReadBack = "confirmed, but not read back"
	endWriteFailed      = "failed"
)

// endWriteState names what the write at the end of the run came to: whether
// the panel confirmed it, whether the accounts could be read after it, and
// whether it was among them.
func endWriteState(confirmed, read, found bool) string {
	switch {
	case !confirmed:
		return endWriteFailed
	case !read || !found:
		return endWriteNotReadBack
	}
	return endWriteReadBack
}

// build says what was tested. A run that cannot establish it does not start.
type build struct {
	// ToolCommit is the Gameplane commit the tool was built from.
	ToolCommit string `json:"toolCommit"`
	// PanelImage is the image the run was told to expect, and PanelImageIDs
	// what the nodes resolved it to for the API Pods at the start.
	PanelImage    string   `json:"panelImage"`
	PanelImageIDs []string `json:"panelImageIDs"`
	// Exploratory is true when the panel image is not named by the tag of
	// the tool's commit. Such a run is no proof of that commit.
	Exploratory bool `json:"exploratory"`
	// Chart is the version the chart that created the database wrote on it.
	// The chart's commit is the checkout the panel was installed from, which
	// the README makes the commit of the tool and of the panel image.
	Chart string `json:"chart"`
	// PostgresImage is the image of the database copies, PostgresImageIDs
	// what the nodes resolved it to, and PostgresMajor the major version
	// the chart noted.
	PostgresImage    string   `json:"postgresImage"`
	PostgresImageIDs []string `json:"postgresImageIDs"`
	PostgresMajor    string   `json:"postgresMajor"`
	// CloudNativePG is the version of the operator that manages the copies.
	CloudNativePG string `json:"cloudNativePG"`
	// Synchronous is how many copies must confirm a change, as configured:
	// "any 1 required", or "none" with one copy.
	Synchronous string `json:"synchronous"`
	Storage     string `json:"storage"`
}

// result is everything the run measured.
type result struct {
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended"`
	Planned  string    `json:"plannedDuration"`
	Finished bool      `json:"finished"`
	Build    build     `json:"build"`
	// Copies is the number of database copies the Cluster asks for, and
	// CopiesReady and Confirming what was observed when the run started.
	Copies      int `json:"copies"`
	CopiesReady int `json:"copiesReadyAtStart"`
	Confirming  int `json:"confirmingCopiesAtStart"`
	// Changes lists what changed in the database's configuration during the
	// run.
	Changes      []string `json:"configurationChanges"`
	Logins       int      `json:"logins"`
	FailedLogins int      `json:"failedLogins"`
	// PlannedWrites is the number of writes the run sends when none is slow.
	PlannedWrites   int      `json:"plannedWrites"`
	Writes          int      `json:"writes"`
	ConfirmedWrites int      `json:"confirmedWrites"`
	LostWrites      []string `json:"lostWrites"`
	// WritesFailing is true while the last write that was sent failed, at
	// any time of the run and whatever the reason. EndWrite is what the one
	// write after the planned time came to.
	WritesFailing  bool    `json:"writesFailingAtEnd"`
	EndWrite       string  `json:"writeAtEnd"`
	Checks         int     `json:"checksOfConfirmedWrites"`
	FailedChecks   int     `json:"failedChecks"`
	Hours          []hour  `json:"hours"`
	Kills          []*kill `json:"kills"`
	FailedKills    int     `json:"failedKills"`
	Connections    []int   `json:"openConnections"`
	FailedReadings int     `json:"failedReadingsOfOpenConnections"`
	APIRestarts    int     `json:"apiRestarts"`
	// APIPods is the number of API Pods at the start, APIPodsGone how many of
	// them are no longer there, and APIPodsNew how many came since.
	APIPods     int `json:"apiPodsAtStart"`
	APIPodsGone int `json:"apiPodsGone"`
	APIPodsNew  int `json:"apiPodsNew"`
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

// mostFailing is the most time one loss kept writes failing, over all its
// interruptions.
func (r *result) mostFailing() time.Duration {
	var most float64
	for _, k := range r.Kills {
		most = max(most, k.FailingSeconds)
	}
	return time.Duration(most * float64(time.Second))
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
	// The losses below see only what follows a loss. Writes that fail for
	// another reason at the end of the run are few against a day of
	// requests, so the end is looked at on its own.
	if r.WritesFailing {
		out = append(out, "the last write of the run failed: writes did not work when the run ended")
	}
	if r.EndWrite != endWriteReadBack {
		state := r.EndWrite
		if state == "" {
			state = "not made"
		}
		out = append(out, "the write at the end of the run: "+state)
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
	} else if failing := r.mostFailing(); failing > maxOutage {
		// Many short interruptions after one loss are no better than a long one.
		out = append(out, fmt.Sprintf("one loss kept writes failing for %s in several interruptions, more than %s", failing.Round(time.Second), maxOutage))
	}
	if r.APIRestarts > 0 {
		out = append(out, fmt.Sprintf("the API restarted %d time(s)", r.APIRestarts))
	}
	// The tool stops database Pods only. An API Pod that is replaced takes its
	// restart count and its connections with it, and may run another image.
	if r.APIPodsGone > 0 || r.APIPodsNew > 0 {
		out = append(out, fmt.Sprintf("the API Pods changed during the run: %d of %d are gone, %d are new", r.APIPodsGone, r.APIPods, r.APIPodsNew))
	}
	for _, change := range r.Changes {
		out = append(out, "the database's configuration changed during the run: "+change)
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
	if r.Build.Exploratory {
		verdict += " (exploratory: the panel image is not tied to the tool's commit, so this is no proof of it)"
	}
	fmt.Fprintf(&b, "Database run: %s\n", verdict)
	fmt.Fprintf(&b, "From %s to %s (planned %s), %d database copies.\n",
		r.Started.UTC().Format(time.RFC3339), r.Ended.UTC().Format(time.RFC3339), r.Planned, r.Copies)
	fmt.Fprintf(&b, "Ready at the start: %d copies, %d confirming each change (configured: %s).\n", r.CopiesReady, r.Confirming, r.Build.Synchronous)
	fmt.Fprintf(&b, "Tool commit: %s.\n", r.Build.ToolCommit)
	fmt.Fprintf(&b, "Panel image: %s, resolved to %s.\n", r.Build.PanelImage, strings.Join(r.Build.PanelImageIDs, ", "))
	fmt.Fprintf(&b, "Chart version: %s. CloudNativePG: %s.\n", r.Build.Chart, r.Build.CloudNativePG)
	fmt.Fprintf(&b, "PostgreSQL %s: %s, resolved to %s. Volume of each copy: %s.\n", r.Build.PostgresMajor, r.Build.PostgresImage, strings.Join(r.Build.PostgresImageIDs, ", "), r.Build.Storage)
	fmt.Fprintf(&b, "Sign-ins: %d, failed %d.\n", r.Logins, r.FailedLogins)
	fmt.Fprintf(&b, "Requests: %d, failed %d, of which %d in steady use (more than %s after a loss).\n", requests, failed, steady, afterKill)
	fmt.Fprintf(&b, "Writes: %d of %d planned, confirmed %d, lost %d, checked %d time(s).\n", r.Writes, r.PlannedWrites, r.ConfirmedWrites, len(r.LostWrites), r.Checks)
	fmt.Fprintf(&b, "Write at the end of the run: %s.\n", r.EndWrite)
	interruptions := 0
	for _, k := range r.Kills {
		interruptions += k.Interruptions
	}
	fmt.Fprintf(&b, "Losses of the main copy: %d, with %d interruption(s) of writes; longest time without a working write %s, most failing time after one loss %s.\n",
		len(r.Kills), interruptions, r.longestOutage().Round(time.Second), r.mostFailing().Round(time.Second))
	fmt.Fprintf(&b, "Open database connections of the API (median): %d in the first third, %d in the last third, from %d reading(s), %d failed.\n", firstConns, lastConns, len(r.Connections), r.FailedReadings)
	fmt.Fprintf(&b, "API restarts: %d. API Pods: %d at the start, %d gone, %d new.\n", r.APIRestarts, r.APIPods, r.APIPodsGone, r.APIPodsNew)
	for _, p := range problems {
		fmt.Fprintf(&b, "Problem: %s.\n", p)
	}
	return b.String()
}
