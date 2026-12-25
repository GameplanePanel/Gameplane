package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// passing returns the result of a clean six-hour run.
func passing() *result {
	start := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	r := &result{
		Started: start, Ended: start.Add(6 * time.Hour), Planned: "6h0m0s", Finished: true,
		Copies: 3, CopiesReady: 3, Confirming: 2, APIPods: 1, Logins: 360, PlannedWrites: 4320, Writes: 4320, ConfirmedWrites: 4300, Checks: 12,
		Connections: []int{4, 5, 4, 5, 4, 5}, EndWrite: endWriteReadBack,
	}
	for i := range 6 {
		r.Hours = append(r.Hours, hour{Requests: 780, Failed: 4})
		r.Kills = append(r.Kills, &kill{At: start.Add(time.Duration(i) * time.Hour), Pod: "gameplane-db-1", OutageSeconds: 10, Interruptions: 1, FailingSeconds: 10, Confirming: 2, ConfirmedBefore: 700 * (i + 1), ConfirmedAfter: 700, CopiesBack: true})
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
		"last write failed":    {func(r *result) { r.WritesFailing = true }, "the last write of the run failed"},
		"end write failed":     {func(r *result) { r.EndWrite = endWriteFailed }, "the write at the end of the run: failed"},
		"end write not read":   {func(r *result) { r.EndWrite = endWriteNotReadBack }, "the write at the end of the run: confirmed, but not read back"},
		"no end write":         {func(r *result) { r.EndWrite = "" }, "the write at the end of the run: not made"},
		"API Pod replaced":     {func(r *result) { r.APIPodsGone, r.APIPodsNew = 1, 1 }, "the API Pods changed during the run: 1 of 1 are gone, 1 are new"},
		"API Pod added":        {func(r *result) { r.APIPodsNew = 1 }, "0 of 1 are gone, 1 are new"},
		"copies changed":       {func(r *result) { r.Changes = []string{"copies 3 to 2"} }, "configuration changed during the run: copies 3 to 2"},
		"many short outages": {func(r *result) {
			r.Kills[1].Interruptions, r.Kills[1].OutageSeconds, r.Kills[1].FailingSeconds = 4, 30, 120
		}, "kept writes failing for 2m0s in several interruptions"},
		"outage of 91 seconds": {func(r *result) { r.Kills[1].OutageSeconds, r.Kills[1].FailingSeconds = 91, 91 }, "kept writes failing for 1m31s, more than 1m30s"},
		"outage of 90 seconds": {func(r *result) { r.Kills[1].OutageSeconds, r.Kills[1].FailingSeconds = 90, 90 }, ""},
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
	const commit = "0123456789abcdef0123456789abcdef01234567"
	build := []string{"--panel-image=ghcr.io/gameplanepanel/gameplane/api:sha-0123456", "--tool-commit=" + commit}
	with := func(args ...string) []string { return append(append([]string{}, args...), build...) }
	cfg, err := parseFlags(with("--api=http://gameplane-api.soak.svc", "--namespace=soak"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.duration != 24*time.Hour || cfg.killEvery != 30*time.Minute || cfg.cluster != "gameplane-db" || cfg.copies != 0 || cfg.settle != 10*time.Minute {
		t.Fatalf("defaults: %s, a loss every %s, cluster %q, %d copies, settle %s", cfg.duration, cfg.killEvery, cfg.cluster, cfg.copies, cfg.settle)
	}
	for name, args := range map[string][]string{
		"no namespace":     with("--api=http://x"),
		"writes too fast":  with("--api=http://x", "--namespace=soak", "--write-every=100ms"),
		"logins too fast":  with("--api=http://x", "--namespace=soak", "--login-every=5s"),
		"losses too close": with("--api=http://x", "--namespace=soak", "--kill-every=1m"),
		// The tests are not built from a checkout with version control
		// information, so without --tool-commit the commit is not known.
		"no panel image":       {"--api=http://x", "--namespace=soak", "--tool-commit=" + commit},
		"no tool commit":       {"--api=http://x", "--namespace=soak", "--panel-image=ghcr.io/gameplanepanel/gameplane/api@sha256:ab"},
		"image of another one": {"--api=http://x", "--namespace=soak", "--tool-commit=" + commit, "--panel-image=ghcr.io/gameplanepanel/gameplane/api:sha-fedcba9"},
		// A tag that can be moved, and a digest that nothing ties to a commit.
		"image by another tag": {"--api=http://x", "--namespace=soak", "--tool-commit=" + commit, "--panel-image=ghcr.io/gameplanepanel/gameplane/api:edge"},
		"image by digest":      {"--api=http://x", "--namespace=soak", "--tool-commit=" + commit, "--panel-image=ghcr.io/gameplanepanel/gameplane/api@sha256:ab"},
		// A ticker of no length would stop the tool after it had started.
		"no time between readings": with("--api=http://x", "--namespace=soak", "--sample-every=0s"),
		"readings back in time":    with("--api=http://x", "--namespace=soak", "--sample-every=-1m"),
		"no time between writes":   with("--api=http://x", "--namespace=soak", "--write-every=0s"),
		"no time between sign-ins": with("--api=http://x", "--namespace=soak", "--login-every=0s"),
		"no time between losses":   with("--api=http://x", "--namespace=soak", "--kill-every=0s"),
		"no length":                with("--api=http://x", "--namespace=soak", "--duration=0s"),
		"negative wait":            with("--api=http://x", "--namespace=soak", "--settle=-1s"),
	} {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// A run that says of itself that it is no proof may name any image.
	for _, image := range []string{"ghcr.io/gameplanepanel/gameplane/api:edge", "ghcr.io/gameplanepanel/gameplane/api@sha256:ab"} {
		cfg, err := parseFlags([]string{"--api=http://x", "--namespace=soak", "--tool-commit=" + commit, "--panel-image=" + image, "--exploratory"})
		if err != nil || !cfg.exploratory {
			t.Errorf("--exploratory with %s: %v", image, err)
		}
	}
	t.Setenv(passwordEnv, "")
	if _, err := parseFlags(with("--api=http://x", "--namespace=soak")); err == nil {
		t.Error("an empty password gave no error")
	}
}

// Only the tag of the tool's own commit names the build that is tested.
func TestCommitTag(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	for image, want := range map[string]bool{
		"ghcr.io/gameplanepanel/gameplane/api:sha-0123456":            true,
		"ghcr.io/gameplanepanel/gameplane/api:sha-0123456789ab":       true,
		"registry.example:5000/gameplane/api:sha-0123456":             true,
		"ghcr.io/gameplanepanel/gameplane/api:sha-1234567":            false,
		"ghcr.io/gameplanepanel/gameplane/api:sha-0123":               false,
		"ghcr.io/gameplanepanel/gameplane/api:sha-":                   false,
		"ghcr.io/gameplanepanel/gameplane/api@sha256:0123456789abcd":  false,
		"registry.example:5000/gameplane/api:v0.7.0":                  false,
		"ghcr.io/gameplanepanel/gameplane/api:edge":                   false,
		"ghcr.io/gameplanepanel/gameplane/api:latest":                 false,
		"ghcr.io/gameplanepanel/gameplane/api":                        false,
		"ghcr.io/gameplanepanel/gameplane/api:sha-0123456@sha256:abc": false,
		"ghcr.io/gameplanepanel/gameplane/api:sha-1234567@sha256:abc": false,
	} {
		if got := commitTag(image, commit); got != want {
			t.Errorf("commitTag(%q) = %v, want %v", image, got, want)
		}
	}
}

// A run with another image passes or fails as any run, and says in its first
// line that it proves nothing about the commit.
func TestExploratoryRun(t *testing.T) {
	r := passing()
	r.Build.Exploratory = true
	if got := r.summary(); !strings.HasPrefix(got, "Database run: PASS (exploratory:") {
		t.Fatalf("summary of an exploratory run: %q", got)
	}
	r.LostWrites = []string{"soak-1"}
	if got := r.summary(); !strings.HasPrefix(got, "Database run: FAIL (exploratory:") {
		t.Fatalf("summary of a failed exploratory run: %q", got)
	}
}

// What the Cluster asks for is the number of copies of the run, whatever is
// ready when it starts.
func TestParseSettings(t *testing.T) {
	const three = `{"metadata":{"labels":{"app.kubernetes.io/version":"0.6.4"},"annotations":{"gameplane.local/postgres-major":"18"}},
		"spec":{"instances":3,"imageName":"postgresql:18.7@sha256:ab","storage":{"size":"4Gi"},
		"postgresql":{"synchronous":{"method":"any","number":1,"dataDurability":"required"}}}}`
	got, err := parseSettings([]byte(three))
	want := settings{copies: 3, image: "postgresql:18.7@sha256:ab", synchronous: "any 1 required", confirming: 1, storage: "4Gi", chart: "0.6.4", major: "18"}
	if err != nil || got != want {
		t.Fatalf("parseSettings = %+v, %v; want %+v", got, err, want)
	}
	one := strings.NewReplacer(`"instances":3`, `"instances":1`, `,
		"postgresql":{"synchronous":{"method":"any","number":1,"dataDurability":"required"}}`, "").Replace(three)
	got, err = parseSettings([]byte(one))
	if err != nil || got.copies != 1 || got.confirming != 0 || got.synchronous != "none" {
		t.Fatalf("one copy: %+v, %v", got, err)
	}
	for name, raw := range map[string]string{
		"not JSON":              "{",
		"no copies":             strings.Replace(three, `"instances":3`, `"instances":0`, 1),
		"copies none confirm":   strings.Replace(one, `"instances":1`, `"instances":3`, 1),
		"no image":              strings.Replace(three, `"imageName":"postgresql:18.7@sha256:ab",`, "", 1),
		"no version of a chart": strings.Replace(three, `"app.kubernetes.io/version":"0.6.4"`, "", 1),
		"no major version":      strings.Replace(three, `"gameplane.local/postgres-major":"18"`, "", 1),
	} {
		if _, err := parseSettings([]byte(raw)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestFollowingCopies(t *testing.T) {
	for want, s := range map[int]settings{
		2: {copies: 3, confirming: 1},
		1: {copies: 2, confirming: 1},
		0: {copies: 1},
	} {
		if got := s.following(); got != want {
			t.Errorf("%+v: %d following, want %d", s, got, want)
		}
	}
}

func TestSettingsChanges(t *testing.T) {
	start := settings{copies: 3, image: "a", synchronous: "any 1 required"}
	if got := start.changes(start); len(got) != 0 {
		t.Fatalf("the same settings differ: %v", got)
	}
	got := strings.Join(start.changes(settings{copies: 2, image: "b", synchronous: "none"}), "; ")
	if got != `copies 3 to 2; image a to b; confirming copies "any 1 required" to "none"` {
		t.Fatalf("changes = %q", got)
	}
}

func TestCheckImage(t *testing.T) {
	const tag, digest = "ghcr.io/x/api:sha-0123456", "ghcr.io/x/api@sha256:aa"
	good := apiState{restarts: map[string]int{"a": 0, "b": 0}, asked: []string{tag, tag}, images: []string{digest}}
	for name, tc := range map[string]struct {
		state apiState
		want  string
		ok    bool
	}{
		"the tag everywhere":      {good, tag, true},
		"the digest everywhere":   {good, digest, true},
		"another tag asked":       {apiState{restarts: good.restarts, asked: []string{tag, "ghcr.io/x/api:edge"}, images: good.images}, tag, false},
		"one tag, two images":     {apiState{restarts: good.restarts, asked: good.asked, images: []string{digest, "ghcr.io/x/api@sha256:bb"}}, tag, false},
		"another digest":          {apiState{restarts: good.restarts, asked: good.asked, images: []string{"ghcr.io/x/api@sha256:bb"}}, digest, false},
		"an image not resolved":   {apiState{restarts: good.restarts, asked: good.asked, images: good.images, unresolved: 1}, tag, false},
		"no image resolved":       {apiState{restarts: good.restarts, asked: good.asked}, tag, false},
		"no Pod":                  {apiState{}, tag, false},
		"a Pod without the API":   {apiState{restarts: good.restarts, asked: good.asked, images: good.images, missing: 1}, tag, false},
		"digest of a longer name": {apiState{restarts: good.restarts, asked: good.asked, images: []string{"ghcr.io/x/api@sha256:aab"}}, digest, false},
	} {
		if err := tc.state.checkImage(tc.want); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMetricValue(t *testing.T) {
	page := "# TYPE cnpg_gameplane_replication_confirming gauge\n" +
		"cnpg_gameplane_replication_confirming_other 9\n" +
		"cnpg_gameplane_replication_confirming 2\n"
	if got, err := metricValue(strings.NewReader(page), confirmingMetric); err != nil || got != 2 {
		t.Fatalf("metricValue = %d, %v; want 2", got, err)
	}
	// A following copy does not serve the count: that is an error, not zero.
	if _, err := metricValue(strings.NewReader("cnpg_collector_up 1\n"), confirmingMetric); err == nil {
		t.Fatal("a page without the count gave no error")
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
	if k.OutageSeconds != 97 || k.ConfirmedAfter != 2 || k.Interruptions != 1 || k.FailingSeconds != 97 {
		t.Fatalf("a later working write changed the outage: %v s, %d interruption(s), %v s failing", k.OutageSeconds, k.Interruptions, k.FailingSeconds)
	}
}

// Writes that fail again after one worked are another interruption: the two
// are not one long outage from the first failure to the last recovery.
func TestSeparateInterruptionsOfALoss(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	second := func(n int) time.Time { return at.Add(time.Duration(n) * time.Second) }
	k := &kill{At: at}
	k.failed(second(1), second(6))
	k.succeeded(second(11))
	if k.OutageSeconds != 10 || k.Interruptions != 1 || k.failing {
		t.Fatalf("first interruption: %v s, %d, failing %v", k.OutageSeconds, k.Interruptions, k.failing)
	}
	// 49 quiet seconds, then 20 more seconds without a working write.
	k.succeeded(second(55))
	k.failed(second(60), second(65))
	k.failed(second(65), second(70))
	k.succeeded(second(80))
	if k.OutageSeconds != 20 || k.Interruptions != 2 || k.FailingSeconds != 30 || k.FailedWrites != 3 || k.failing {
		t.Fatalf("two interruptions: longest %v s, %d, sum %v s, %d failed, failing %v", k.OutageSeconds, k.Interruptions, k.FailingSeconds, k.FailedWrites, k.failing)
	}
	r := passing()
	r.Kills[0] = k
	k.ConfirmedBefore, k.CopiesBack = 10, true
	if got := r.problems(); len(got) != 0 {
		t.Fatalf("two short interruptions are a problem: %v", got)
	}
}

// The limit is 90 seconds and no less: an interruption of exactly 90 seconds
// passes, one second more does not.
func TestOutageAtTheLimit(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	for seconds, pass := range map[int]bool{90: true, 91: false} {
		k := &kill{At: at, ConfirmedBefore: 10, CopiesBack: true}
		k.failed(at, at.Add(5*time.Second))
		k.succeeded(at.Add(time.Duration(seconds) * time.Second))
		r := passing()
		r.Kills[0] = k
		if got := r.problems(); (len(got) == 0) != pass {
			t.Errorf("%d seconds: problems %v", seconds, got)
		}
	}
}

// A run that ends while writes still fail does not pass, however short the
// interruption was by then, and its length runs to the last failed write.
func TestRunEndsDuringAnOutage(t *testing.T) {
	at := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	k := &kill{At: at, ConfirmedBefore: 10, CopiesBack: true}
	k.failed(at, at.Add(5*time.Second))
	k.succeeded(at.Add(8 * time.Second))
	k.failed(at.Add(20*time.Second), at.Add(25*time.Second))
	k.failed(at.Add(25*time.Second), at.Add(32*time.Second))
	if k.OutageSeconds != 12 || k.FailingSeconds != 20 || k.Interruptions != 2 || !k.failing {
		t.Fatalf("at the end: longest %v s, sum %v s, %d, failing %v", k.OutageSeconds, k.FailingSeconds, k.Interruptions, k.failing)
	}
	r := passing()
	r.Kills[5] = k
	if got := strings.Join(r.problems(), "; "); !strings.Contains(got, "writes did not work again after the loss at 00:00") {
		t.Fatalf("problems = %q", got)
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
	if gone, added := c.replaced(); gone != 1 || added != 1 {
		t.Fatalf("replaced = %d gone, %d new; want 1 and 1", gone, added)
	}
}

// A Pod replaced by one that never restarts shows no restart at all: the
// replacement itself has to be seen, also when the first Pod set is back.
func TestReplacedPods(t *testing.T) {
	c := newRestartCounter(map[string]int{"a": 0, "b": 0})
	c.add(map[string]int{"a": 0, "b": 0})
	if gone, added := c.replaced(); gone != 0 || added != 0 {
		t.Fatalf("nothing changed: %d gone, %d new", gone, added)
	}
	if got := c.add(map[string]int{"b": 0, "c": 0}); got != 0 {
		t.Fatalf("restarts = %d, want 0", got)
	}
	if gone, added := c.replaced(); gone != 1 || added != 1 {
		t.Fatalf("a replaced by c: %d gone, %d new", gone, added)
	}
	// One more Pod for a while, then only b again.
	c.add(map[string]int{"b": 0, "c": 0, "d": 0})
	c.add(map[string]int{"b": 0})
	if gone, added := c.replaced(); gone != 1 || added != 2 {
		t.Fatalf("after c and d left: %d gone, %d new; want 1 and 2", gone, added)
	}
	// A look that fails to see a Pod of the start counts it as gone for good.
	c = newRestartCounter(map[string]int{"a": 0})
	c.add(map[string]int{})
	c.add(map[string]int{"a": 0})
	if gone, added := c.replaced(); gone != 1 || added != 0 {
		t.Fatalf("a missing for one look: %d gone, %d new; want 1 and 0", gone, added)
	}
}

func apiPod(uid, image, imageID string, restarts int32, others ...corev1.ContainerStatus) corev1.Pod {
	pod := corev1.Pod{}
	pod.UID = types.UID(uid)
	pod.Spec.Containers = []corev1.Container{{Name: "api", Image: image}}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "api", ImageID: imageID, RestartCount: restarts}}
	for _, other := range others {
		pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: other.Name, Image: other.Image})
		pod.Status.ContainerStatuses = append(pod.Status.ContainerStatuses, other)
	}
	return pod
}

// Containers that a cluster adds to the API Pods are not the panel: their
// images and their restarts are none of the run's.
func TestOnlyTheAPIContainerCounts(t *testing.T) {
	const tag, id = "ghcr.io/x/api:sha-0123456", "ghcr.io/x/api@sha256:aa"
	proxy := corev1.ContainerStatus{Name: "istio-proxy", Image: "docker.io/istio/proxyv2:1.24", ImageID: "docker.io/istio/proxyv2@sha256:cc"}
	start := podsState([]corev1.Pod{apiPod("a", tag, id, 0, proxy), apiPod("b", tag, id, 0, proxy)})
	if err := start.checkImage(tag); err != nil {
		t.Fatalf("API Pods with a proxy beside the panel: %v", err)
	}
	if len(start.asked) != 2 || len(start.images) != 1 || start.images[0] != id {
		t.Fatalf("asked %v, resolved %v", start.asked, start.images)
	}
	// The proxy restarts, the panel does not.
	proxy.RestartCount = 3
	counter := newRestartCounter(start.restarts)
	if got := counter.add(podsState([]corev1.Pod{apiPod("a", tag, id, 0, proxy), apiPod("b", tag, id, 0, proxy)}).restarts); got != 0 {
		t.Fatalf("restarts of a proxy counted as restarts of the API: %d", got)
	}
	// The panel restarts.
	if got := counter.add(podsState([]corev1.Pod{apiPod("a", tag, id, 2, proxy), apiPod("b", tag, id, 0, proxy)}).restarts); got != 2 {
		t.Fatalf("restarts of the API = %d, want 2", got)
	}
	// The proxy's image is resolved and the panel's is not yet.
	if err := podsState([]corev1.Pod{apiPod("a", tag, "", 0, proxy)}).checkImage(tag); err == nil {
		t.Fatal("an API container without a resolved image passed on the image of the proxy")
	}
	// A Pod with the label of the API and no api container.
	stray := apiPod("c", tag, id, 0)
	stray.Spec.Containers[0].Name, stray.Status.ContainerStatuses[0].Name = "other", "other"
	state := podsState([]corev1.Pod{apiPod("a", tag, id, 0), stray})
	if err := state.checkImage(tag); err == nil || !strings.Contains(err.Error(), "no container named api") {
		t.Fatalf("a Pod without the api container: %v", err)
	}
	// Another image in the api container of one Pod is still seen.
	if err := podsState([]corev1.Pod{apiPod("a", tag, id, 0), apiPod("b", "ghcr.io/x/api:edge", "ghcr.io/x/api@sha256:bb", 0)}).checkImage(tag); err == nil {
		t.Fatal("an API Pod on another image passed")
	}
}

// Writes that fail in steady use, with no loss of the main copy before them,
// must not let the run end as a pass: not when the last writes fail, and not
// when the database only reads.
func TestWritesFailingWhenTheRunEnds(t *testing.T) {
	failure := errors.New("POST /users: status 500")
	start := time.Now().Add(-23 * time.Hour)
	s := &soak{res: &result{Started: start}}
	s.res.Kills = []*kill{{At: start.Add(22 * time.Hour), ConfirmedBefore: 10, CopiesBack: true}}
	s.record(nil, time.Now(), true)
	if s.res.WritesFailing {
		t.Fatal("writes failing after a write that worked")
	}
	// The last two writes fail, long after the last loss.
	s.record(failure, time.Now(), true)
	s.record(failure, time.Now(), true)
	if !s.res.WritesFailing || s.lastKill().failing {
		t.Fatalf("after two failed writes in steady use: failing %v, laid to the loss %v", s.res.WritesFailing, s.lastKill().failing)
	}
	// Reads and sign-ins that still work do not make writes work.
	s.record(nil, time.Now(), false)
	if !s.res.WritesFailing {
		t.Fatal("a sign-in that worked hid the failing writes")
	}
	r := passing()
	r.WritesFailing = true
	if got := strings.Join(r.problems(), "; "); !strings.Contains(got, "the last write of the run failed") {
		t.Fatalf("problems = %q", got)
	}
	// Writes that work again just before the end are no problem.
	s.record(nil, time.Now(), true)
	if s.res.WritesFailing {
		t.Fatal("writes failing after they worked again")
	}
	// A failed sign-in is not a failed write.
	s.record(failure, time.Now(), false)
	if s.res.WritesFailing {
		t.Fatal("a failed sign-in counted as a failed write")
	}
}

func TestWriteAtTheEnd(t *testing.T) {
	for _, tc := range []struct {
		confirmed, read, found bool
		want                   string
	}{
		{true, true, true, endWriteReadBack},
		{false, true, false, endWriteFailed},
		{false, false, false, endWriteFailed},
		{true, false, false, endWriteNotReadBack},
		{true, true, false, endWriteNotReadBack},
	} {
		if got := endWriteState(tc.confirmed, tc.read, tc.found); got != tc.want {
			t.Errorf("endWriteState(%v, %v, %v) = %q, want %q", tc.confirmed, tc.read, tc.found, got, tc.want)
		}
	}
	r := passing()
	if got := r.summary(); !strings.Contains(got, "Write at the end of the run: confirmed and read back.") {
		t.Fatalf("summary: %q", got)
	}
}
