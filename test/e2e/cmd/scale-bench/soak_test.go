package main

import (
	"io"
	"slices"
	"strings"
	"testing"
)

// tenMinutesApart builds checkpoints 10 minutes apart.
func tenMinutesApart(values ...float64) (hours, out []float64) {
	for i := range values {
		hours = append(hours, float64(i)/6)
	}
	return hours, values
}

func TestJudge(t *testing.T) {
	limit := Limit{Absolute: 10, Share: 0.05}
	for name, tc := range map[string]struct {
		values []float64
		want   string
	}{
		"flat":              {[]float64{60, 66, 66, 66, 66, 66, 66, 66}, verdictSteady},
		"noise":             {[]float64{66, 70, 64, 68, 65, 71, 66, 69, 64, 67}, verdictSteady},
		"warm-up only":      {[]float64{20, 50, 66, 66, 67, 66, 66, 67, 66, 66, 66, 66}, verdictSteady},
		"leak":              {[]float64{66, 70, 74, 78, 82, 86, 90, 94, 98, 102}, verdictGrowing},
		"leak with noise":   {[]float64{66, 73, 71, 80, 79, 88, 85, 96, 95, 104}, verdictGrowing},
		"one spike":         {[]float64{66, 66, 66, 66, 66, 400, 66, 66, 66, 66}, verdictSteady},
		"slow, under limit": {[]float64{66, 66, 67, 67, 68, 68, 69, 69, 70, 70}, verdictSteady},
		"falling":           {[]float64{90, 88, 80, 76, 70, 66, 60, 55, 50, 45}, verdictSteady},
		// One step to a new level, then flat: not a leak.
		"step":      {[]float64{66, 66, 66, 66, 66, 66, 66, 66, 90, 90, 90, 90, 90, 90}, verdictSteady},
		"late leak": {[]float64{66, 66, 66, 66, 66, 66, 66, 66, 66, 66, 70, 74, 78, 82, 86, 90}, verdictGrowing},
		"too short": {[]float64{66, 70, 74, 78}, verdictUnknown},
		"empty":     {nil, verdictUnknown},
	} {
		hours, values := tenMinutesApart(tc.values...)
		if got := judge(name, hours, values, limit); got.Verdict != tc.want {
			t.Errorf("%s: verdict %q, want %q (%+v)", name, got.Verdict, tc.want, got)
		}
	}
	hours, values := tenMinutesApart(66, 70, 74, 78, 82, 86, 90, 94, 98, 102)
	got := judge("x", hours, values, limit)
	// Three of ten checkpoints are warm-up; 4 per 10 minutes is 24 per hour.
	if got.First != 78 || got.Last != 102 || got.Max != 102 || !near(got.PerHour, 24) || !near(got.Growth, 24) {
		t.Errorf("unexpected %+v", got)
	}
}

func TestJudgeShareOfMedian(t *testing.T) {
	// 15 more of 400 is under 5%, although it is above the absolute part.
	hours, values := tenMinutesApart(400, 400, 400, 403, 406, 409, 412, 415)
	if got := judge("x", hours, values, Limit{Absolute: 10, Share: 0.05}); got.Verdict != verdictSteady {
		t.Errorf("unexpected %+v", got)
	}
}

func TestLimitFor(t *testing.T) {
	if limitFor("api "+metricGoroutines) != limits[metricGoroutines] ||
		limitFor("agent-1 "+metricOpenFiles) != limits[metricOpenFiles] ||
		limitFor(objectsPrefix+"pods") != limits[objectsPrefix] {
		t.Fatal("wrong limit")
	}
}

func TestReadings(t *testing.T) {
	samples, err := parseMetrics([]byte(`go_goroutines 66
process_open_fds 21
go_memstats_heap_inuse_bytes 1.048576e+07
process_resident_memory_bytes 2.097152e+07
process_start_time_seconds 1700
workqueue_depth{name="gameserver"} 2
workqueue_depth{name="backup"} 1
apiserver_resource_objects{group="",resource="pods"} 12
apiserver_resource_objects{group="gameplane.local",resource="gameservers"} 3
apiserver_resource_objects{group="events.k8s.io",resource="events"} 99
apiserver_resource_objects{group="coordination.k8s.io",resource="leases"} 9
apiserver_resource_objects{group="",resource="gone"} -1
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]float64{}
	if start := processReadings("op", samples, values); start != 1700 {
		t.Errorf("start %v", start)
	}
	for name, want := range map[string]float64{
		"op " + metricGoroutines: 66, "op " + metricOpenFiles: 21, "op " + metricHeap: 10,
		"op " + metricMemory: 20, "op " + metricQueue: 3,
	} {
		if values[name] != want {
			t.Errorf("%s = %v, want %v", name, values[name], want)
		}
	}
	objects := map[string]float64{}
	objectReadings(samples, objects)
	if len(objects) != 2 || objects[objectsPrefix+"pods"] != 12 || objects[objectsPrefix+"gameservers.gameplane.local"] != 3 {
		t.Errorf("unexpected %v", objects)
	}
}

func TestLeftovers(t *testing.T) {
	before := map[string]float64{"a": 3, "b": 5}
	got := leftovers(before, map[string]float64{"a": 3, "b": 4, "c": 1})
	if !slices.Equal(got, []string{"c 1, was 0"}) {
		t.Fatalf("got %v", got)
	}
}

func TestRestartedAndRaised(t *testing.T) {
	before := Checkpoint{
		Starts: map[string]float64{"api": 1, "operator": 1},
		Values: map[string]float64{"api " + metricGoroutines: 66, "operator " + metricGoroutines: 400,
			"api " + metricOpenFiles: 20, objectsPrefix + "pods": 5},
	}
	after := Checkpoint{
		Starts: map[string]float64{"api": 1, "operator": 2, "agent-0": 7},
		Values: map[string]float64{"api " + metricGoroutines: 90, "operator " + metricGoroutines: 900,
			"api " + metricOpenFiles: 22, objectsPrefix + "pods": 50},
	}
	if got := restarted(before, after); !slices.Equal(got, []string{"operator"}) {
		t.Errorf("restarted %v", got)
	}
	// The operator restarted and objects are not a process: only the API counts.
	if got := raised(before, after); !slices.Equal(got, []string{"api goroutines rose from 66.0 to 90.0"}) {
		t.Errorf("raised %v", got)
	}
}

func TestTrendsNeedEveryCheckpoint(t *testing.T) {
	cps := []Checkpoint{
		{Hours: 0, Values: map[string]float64{"b x": 1, "a x": 1, "late": 1}},
		{Hours: 1, Values: map[string]float64{"b x": 1, "a x": 1}},
	}
	got := trends(cps)
	if len(got) != 2 || got[0].Name != "a x" || got[1].Name != "b x" {
		t.Fatalf("got %+v", got)
	}
}

func TestSoakProblemsAndReport(t *testing.T) {
	k := &Soak{Hours: 2, Servers: 25, Real: 2, Viewers: 5,
		Cycles: []Cycle{
			{Number: 1, Sessions: []SessionStats{{Kind: sessionConsole, Count: 10}}, CreateSeconds: []float64{21}},
			{Number: 2, Sessions: []SessionStats{{Kind: sessionConsole, Count: 5, Failed: 1}}, Problems: []string{"a|b"}},
		},
		Trends: []Trend{
			{Name: "api " + metricGoroutines, First: 66, Last: 90, PerHour: 12, Verdict: verdictGrowing},
			{Name: objectsPrefix + "pods", First: 5, Last: 5, Verdict: verdictSteady},
			{Name: objectsPrefix + "secrets", First: 5, Last: 6, Verdict: verdictSteady},
		},
		Faults:    []Fault{{Name: "Operator restart", SettledSeconds: 30, Problems: []string{"slow"}, Restarted: []string{"operator"}}},
		Leftovers: []string{"pods 1, was 0"},
	}
	want := []string{
		"cycle 2: a|b",
		"api goroutines keeps growing: 66.0 to 90.0, 12.00 per hour",
		"Operator restart: slow",
		"left after deleting everything: pods 1, was 0",
	}
	if got := k.problems(); !slices.Equal(got, want) {
		t.Fatalf("problems %v", got)
	}
	out := renderSoak(&Result{Label: "x", Soak: k})
	for _, want := range []string{"**4 problems** after 2.0 hours and 2 cycles", "- cycle 2: a|b",
		"| api goroutines | 66.0 | 90.0 |", "| objects: secrets |", "| " + sessionConsole + " | 15 | 1 |",
		"| server created | 1 | - | 21.0 | 21.0 |", "| Operator restart | 0.0 | 30.0 | 0.0 | operator | 0 | PROBLEM |"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "objects: pods") {
		t.Error("an unchanged object count is listed")
	}
	if out := renderSoak(&Result{Soak: &Soak{}}); !strings.Contains(out, "**no problems found**") {
		t.Errorf("empty run:\n%s", out)
	}
}

func TestParseFlagsSoak(t *testing.T) {
	base := []string{"--context=k", "--api-url=u", "--admin-user=a", "--admin-password-file=p"}
	if c, err := parseFlags(append(base, "--soak=2h"), io.Discard); err != nil || c.soakServers != 25 || c.realServers != 2 {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	for _, bad := range [][]string{
		{"--soak=5m"}, // shorter than one cycle
		{"--soak=1h", "--soak-quiet=30s"},
		{"--soak=1h", "--soak-cycle=4m", "--soak-quiet=3m"},
		{"--soak=1h", "--soak-servers=0"},
		{"--soak=1h", "--real-servers=0"},
		{"--soak=-1h"},
	} {
		if _, err := parseFlags(append(base, bad...), io.Discard); err == nil {
			t.Errorf("%v: want error", bad)
		}
	}
}
