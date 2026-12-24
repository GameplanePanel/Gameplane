package main

import (
	"strings"
	"testing"
	"time"
)

// passing returns the result of a clean six-hour run.
func passing() *result {
	start := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	r := &result{
		Started: start, Ended: start.Add(6 * time.Hour), Planned: "6h0m0s", Finished: true,
		Copies: 3, Logins: 360, PlannedWrites: 4320, Writes: 4320, ConfirmedWrites: 4300, Checks: 12,
		Connections: []int{4, 5, 4, 5, 4, 5},
	}
	for i := range 6 {
		r.Hours = append(r.Hours, hour{Requests: 780, Failed: 4})
		r.Kills = append(r.Kills, &kill{At: start.Add(time.Duration(i) * time.Hour), Pod: "gameplane-db-1", OutageSeconds: 10, ConfirmedBefore: 700 * (i + 1), ConfirmedAfter: 700, CopiesBack: true})
	}
	return r
}

func TestProblemsOfACleanRun(t *testing.T) {
	r := passing()
	if got := r.problems(); len(got) != 0 {
		t.Fatalf("a clean run has problems: %v", got)
	}
	if got := r.summary(); !strings.HasPrefix(got, "Database run: PASS\n") {
		t.Fatalf("summary of a clean run: %q", got)
	}
}

func TestProblems(t *testing.T) {
	cases := map[string]struct {
		change func(*result)
		want   string
	}{
		"stopped early":        {func(r *result) { r.Finished = false }, "stopped before its planned end"},
		"lost write":           {func(r *result) { r.LostWrites = []string{"soak-1"} }, "1 confirmed write(s) are gone"},
		"no check":             {func(r *result) { r.Checks = 0 }, "checks of the confirmed writes"},
		"failed check":         {func(r *result) { r.FailedChecks = 1 }, "1 of 13 checks"},
		"failures grow":        {func(r *result) { r.Hours[5].FailedInSteady = 3 }, "grew from 0 in the first third to 3"},
		"connections grow":     {func(r *result) { r.Connections = []int{4, 4, 4, 4, 8, 8} }, "connections grew from 4 to 8"},
		"no readings":          {func(r *result) { r.Connections = nil }, "only 0 reading(s)"},
		"readings mostly fail": {func(r *result) { r.FailedReadings = 7 }, "only 6 reading(s) of the API's open database connections, 7 failed"},
		"readings half fail":   {func(r *result) { r.FailedReadings = 6 }, "only 6 reading(s) of the API's open database connections, 6 failed"},
		"slow all day":         {func(r *result) { r.Writes, r.ConfirmedWrites = 1500, 1500 }, "confirmed only 1500 of 1500 writes (4320 planned)"},
		"steady failures":      {func(r *result) { r.Hours[2].FailedInSteady = 60 }, "60 of 4680 requests failed in steady use"},
		"no loss":              {func(r *result) { r.Kills = nil }, "0 were"},
		"loss not started":     {func(r *result) { r.FailedKills = 2 }, "2 loss(es) of the main copy could not be started"},
		"copies not back":      {func(r *result) { r.Kills[2].CopiesBack = false }, "the copies were not all ready again"},
		"long outage":          {func(r *result) { r.Kills[1].OutageSeconds = 200 }, "kept writes failing for 3m20s"},
		"no write at all":      {func(r *result) { r.Writes, r.ConfirmedWrites = 0, 0 }, "confirmed only 0 of 0 writes (4320 planned)"},
		"no write confirmed":   {func(r *result) { r.ConfirmedWrites = 0 }, "confirmed only 0 of 4320 writes (4320 planned)"},
		"writes mostly fail":   {func(r *result) { r.ConfirmedWrites = 3000 }, "confirmed only 3000 of 4320 writes (4320 planned)"},
		"none before a loss":   {func(r *result) { r.Kills[0].ConfirmedBefore = 0 }, "no write was confirmed before the loss at 00:00"},
		"none after a loss":    {func(r *result) { r.Kills[3].ConfirmedAfter = 0 }, "writes did not work again after the loss at 03:00"},
		"still failing":        {func(r *result) { r.Kills[5].failing = true }, "writes did not work again after the loss at 05:00"},
		"API restarted":        {func(r *result) { r.APIRestarts = 1 }, "the API restarted 1 time(s)"},
		"steady failures even": {func(r *result) { r.Hours[0].FailedInSteady, r.Hours[5].FailedInSteady = 1, 3 }, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := passing()
			tc.change(r)
			got := strings.Join(r.problems(), "; ")
			if tc.want == "" {
				if got != "" {
					t.Fatalf("problems = %q, want none", got)
				}
				return
			}
			if !strings.Contains(got, tc.want) {
				t.Fatalf("problems = %q, want one with %q", got, tc.want)
			}
			if !strings.HasPrefix(r.summary(), "Database run: FAIL\n") {
				t.Fatalf("summary does not say FAIL: %q", r.summary())
			}
		})
	}
}

func TestOpenConnections(t *testing.T) {
	page := "# HELP go_sql_open_connections The number of established connections both in use and idle.\n" +
		"# TYPE go_sql_open_connections gauge\n" +
		"go_sql_open_connections{db_name=\"gameplane\"} 7\n"
	got, err := openConnections(strings.NewReader(page))
	if err != nil || got != 7 {
		t.Fatalf("openConnections = %d, %v; want 7", got, err)
	}
	if _, err := openConnections(strings.NewReader("go_goroutines 12\n")); err == nil {
		t.Fatal("a page without the pool numbers gave no error")
	}
}

func TestParseFlags(t *testing.T) {
	t.Setenv(passwordEnv, "correct-horse-battery")
	cfg, err := parseFlags([]string{"--api=http://gameplane-api.soak.svc", "--namespace=soak"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.duration != 24*time.Hour || cfg.killEvery != 30*time.Minute || cfg.cluster != "gameplane-db" {
		t.Fatalf("defaults: %s, a loss every %s, cluster %q", cfg.duration, cfg.killEvery, cfg.cluster)
	}
	for name, args := range map[string][]string{
		"no namespace":     {"--api=http://x"},
		"writes too fast":  {"--api=http://x", "--namespace=soak", "--write-every=100ms"},
		"logins too fast":  {"--api=http://x", "--namespace=soak", "--login-every=5s"},
		"losses too close": {"--api=http://x", "--namespace=soak", "--kill-every=1m"},
	} {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	t.Setenv(passwordEnv, "")
	if _, err := parseFlags([]string{"--api=http://x", "--namespace=soak"}); err == nil {
		t.Error("an empty password gave no error")
	}
}

// A loss is measured from the start of the first write that failed to the end
// of the first one that worked again, however slowly the failed ones ended.
func TestOutageOfALoss(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	k := &kill{At: at}
	for i := range 6 {
		started := at.Add(time.Duration(i) * 15 * time.Second)
		k.failed(started, started.Add(15*time.Second))
	}
	if k.OutageSeconds != 90 || !k.failing || k.FailedWrites != 6 {
		t.Fatalf("while failing: %v s, failing %v, %d failed", k.OutageSeconds, k.failing, k.FailedWrites)
	}
	k.succeeded(at.Add(97 * time.Second))
	if k.OutageSeconds != 97 || k.failing || k.ConfirmedAfter != 1 {
		t.Fatalf("after the first working write: %v s, failing %v, %d confirmed", k.OutageSeconds, k.failing, k.ConfirmedAfter)
	}
	k.succeeded(at.Add(102 * time.Second))
	if k.OutageSeconds != 97 || k.ConfirmedAfter != 2 {
		t.Fatalf("a later working write changed the outage: %v s", k.OutageSeconds)
	}
}

// A Pod that is replaced takes its restarts out of the list, and the Pod that
// replaces it starts at zero.
func TestRestartCounter(t *testing.T) {
	c := newRestartCounter(map[string]int{"a": 2, "b": 0})
	if got := c.add(map[string]int{"a": 2, "b": 0}); got != 0 {
		t.Fatalf("nothing restarted: %d", got)
	}
	if got := c.add(map[string]int{"a": 3, "b": 0}); got != 1 {
		t.Fatalf("one restart of a: %d", got)
	}
	// a is replaced by c, which restarts twice.
	if got := c.add(map[string]int{"b": 0, "c": 2}); got != 3 {
		t.Fatalf("a replaced by c with two restarts: %d, want 3", got)
	}
	if got := c.add(map[string]int{"b": 0, "c": 2}); got != 3 {
		t.Fatalf("a second look changed the count: %d", got)
	}
}
