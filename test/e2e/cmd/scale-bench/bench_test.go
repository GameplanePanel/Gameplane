package main

import (
	"io"
	"math"
	"slices"
	"strings"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestPercentile(t *testing.T) {
	d := distOf([]float64{4, 1, 3, 2})
	if !near(d.P50, 2.5) || !near(d.P95, 3.85) || d.Max != 4 || d.Count != 4 {
		t.Fatalf("unexpected %+v", d)
	}
	if percentile(nil, 0.5) != 0 || percentile([]float64{7}, 0.95) != 7 {
		t.Fatal("empty or single value wrong")
	}
}

func TestParseMetrics(t *testing.T) {
	in := "# HELP a b\nplain 3\nwith{l=\"x\\\"y,z}\",m=\"1\"} 2.5e+01 1700000000\nskipped 1\nh_bucket{le=\"+Inf\"} 4\n"
	got, err := parseMetrics([]byte(in), func(n string) bool { return n != "skipped" })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Value != 3 || got[1].Labels["l"] != `x"y,z}` || got[1].Value != 25 {
		t.Fatalf("unexpected %+v", got)
	}
	for _, bad := range []string{"noval", `a{l="x} 1`, "a x"} {
		if _, err := parseMetrics([]byte(bad), nil); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestCounterDeltas(t *testing.T) {
	s := func(v float64, l string) Sample {
		return Sample{Name: "c", Labels: map[string]string{"l": l}, Value: v}
	}
	got := counterDeltas([][]Sample{
		{s(10, "a")},
		{s(15, "a"), s(2, "new")},
		{s(3, "a"), s(2, "new")}, // "a" restarted
	})
	sums := sumBy(got, "c", byLabel("l"))
	if sums["a"] != 8 || sums["new"] != 2 {
		t.Fatalf("unexpected %v", sums)
	}
	if counterDeltas([][]Sample{{s(1, "a")}}) != nil {
		t.Fatal("one scrape has no delta")
	}
}

func TestHistogramQuantile(t *testing.T) {
	b := map[float64]float64{0.1: 50, 0.5: 90, 1: 100, math.Inf(1): 100}
	if v, ok := histogramQuantile(0.95, b); !ok || !near(v, 0.75) {
		t.Fatalf("p95 = %v %t", v, ok)
	}
	if v, ok := histogramQuantile(0.99, map[float64]float64{1: 1, math.Inf(1): 10}); !ok || v != 1 {
		t.Fatalf("overflow bucket = %v %t", v, ok)
	}
	if _, ok := histogramQuantile(0.5, map[float64]float64{1: 0, math.Inf(1): 0}); ok {
		t.Fatal("no observations")
	}
}

func TestHistogramBound(t *testing.T) {
	b := map[float64]float64{10: 50, 100: 96, 1000: 100, math.Inf(1): 100}
	if v, ok := histogramBound(0.95, b); !ok || v != 100 {
		t.Fatalf("bound = %v %t", v, ok)
	}
	if v, ok := histogramBound(0.95, map[float64]float64{10: 1, math.Inf(1): 10}); !ok || !math.IsInf(v, 1) {
		t.Fatalf("overflow = %v %t", v, ok)
	}
	if _, ok := histogramBound(0.95, map[float64]float64{math.Inf(1): 0}); ok {
		t.Fatal("no observations")
	}
}

func TestQueueBound(t *testing.T) {
	for v, want := range map[float64]string{100: "under 100 s", 0.1: "under 0.1 s", 9.999999999999999e-05: "under 0.0001 s", 0: "-"} {
		if got := queueBound(v); got != want {
			t.Errorf("queueBound(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestRenderMarkdown(t *testing.T) {
	out := renderMarkdown(&Result{Label: "x", Steps: []Step{
		{N: 10, BringUp: BringUp{Requested: 10, Running: 10},
			Routes:  []RouteStats{{Route: routeList, Count: 10, Non2xx: map[string]int{"429": 2}}},
			Metrics: &MetricsStats{Controllers: []ControllerStats{{Name: "gameserver"}}}},
		{N: 50, Failed: true, Errors: []string{"a|b"}},
	}})
	for _, want := range []string{"| 10 | ok | 10/10 |", "| 50 | FAILED |", "429 x2", "| 10 | gameserver |", "- N=50: a|b"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestParseSteps(t *testing.T) {
	got, err := parseSteps("10, 50,100")
	if err != nil || !slices.Equal(got, []int{10, 50, 100}) {
		t.Fatalf("got %v %v", got, err)
	}
	for _, bad := range []string{"", "0", "10,10", "50,10", "a"} {
		if _, err := parseSteps(bad); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestParseFlagsNeedsContext(t *testing.T) {
	if _, err := parseFlags([]string{"--cleanup-only"}, io.Discard); err == nil {
		t.Fatal("want error without --context")
	}
	if _, err := parseFlags([]string{"--context=k", "--cleanup-only"}, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestRedactArgs(t *testing.T) {
	got := redactArgs([]string{"--admin-password-file", "p", "-admin-password-file=q", "--label=a"})
	if !slices.Equal(got, []string{"--label=a"}) {
		t.Fatalf("got %v", got)
	}
}
