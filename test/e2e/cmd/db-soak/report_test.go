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
		Copies: 3, Logins: 360, ConfirmedWrites: 4300, Checks: 12,
		Connections: []int{4, 5, 4, 5, 4, 5},
	}
	for i := range 6 {
		r.Hours = append(r.Hours, hour{Requests: 780, Failed: 4})
		r.Kills = append(r.Kills, &kill{At: start.Add(time.Duration(i) * time.Hour), Pod: "gameplane-db-1", OutageSeconds: 10, CopiesBack: true})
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
		"no loss":              {func(r *result) { r.Kills = nil }, "0 were"},
		"loss not started":     {func(r *result) { r.FailedKills = 2 }, "2 loss(es) of the main copy could not be started"},
		"copies not back":      {func(r *result) { r.Kills[2].CopiesBack = false }, "the copies were not all ready again"},
		"long outage":          {func(r *result) { r.Kills[1].OutageSeconds = 200 }, "kept requests failing for 3m20s"},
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
