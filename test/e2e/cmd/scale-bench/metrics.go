package main

import (
	"bufio"
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Sample is one line of the Prometheus text exposition format.
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// key identifies a series: name plus sorted labels.
func (s Sample) key() string {
	names := make([]string, 0, len(s.Labels))
	for k := range s.Labels {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(s.Name)
	for _, k := range names {
		b.WriteString("\x00" + k + "\x00" + s.Labels[k])
	}
	return b.String()
}

// parseMetrics parses the text format. keep filters by metric name; nil keeps all.
func parseMetrics(data []byte, keep func(string) bool) ([]Sample, error) {
	var out []Sample
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' {
			continue
		}
		end := strings.IndexAny(line, "{ \t")
		if end <= 0 {
			return nil, fmt.Errorf("malformed metric line %q", line)
		}
		s := Sample{Name: line[:end], Labels: map[string]string{}}
		if keep != nil && !keep(s.Name) {
			continue
		}
		rest := line[end:]
		if rest[0] == '{' {
			var err error
			if rest, err = parseLabels(rest[1:], s.Labels); err != nil {
				return nil, fmt.Errorf("metric %s: %w", s.Name, err)
			}
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			return nil, fmt.Errorf("metric %s: no value", s.Name)
		}
		v, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			return nil, fmt.Errorf("metric %s: %w", s.Name, err)
		}
		s.Value = v
		out = append(out, s)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("scan metrics: %w", err)
	}
	return out, nil
}

// parseLabels reads `k="v",...}` into labels and returns what follows.
func parseLabels(in string, labels map[string]string) (string, error) {
	for {
		in = strings.TrimLeft(in, ", ")
		if strings.HasPrefix(in, "}") {
			return in[1:], nil
		}
		eq := strings.Index(in, `="`)
		if eq < 0 {
			return "", fmt.Errorf("malformed labels %q", in)
		}
		name := in[:eq]
		in = in[eq+2:]
		var val strings.Builder
		i := 0
		for ; i < len(in) && in[i] != '"'; i++ {
			if in[i] == '\\' && i+1 < len(in) {
				i++
				if in[i] == 'n' {
					val.WriteByte('\n')
					continue
				}
			}
			val.WriteByte(in[i])
		}
		if i >= len(in) {
			return "", fmt.Errorf("unterminated label %s", name)
		}
		labels[name] = val.String()
		in = in[i+1:]
	}
}

// counterDeltas returns the increase of every series over consecutive
// scrapes. A series that appears later counts from zero; a value that goes
// down is a restart and counts from zero too.
func counterDeltas(scrapes [][]Sample) []Sample {
	if len(scrapes) < 2 {
		return nil
	}
	prev := map[string]float64{}
	for _, s := range scrapes[0] {
		prev[s.key()] = s.Value
	}
	total := map[string]*Sample{}
	for _, scrape := range scrapes[1:] {
		for _, s := range scrape {
			k := s.key()
			d := s.Value - prev[k]
			if d < 0 {
				d = s.Value
			}
			prev[k] = s.Value
			if t, ok := total[k]; ok {
				t.Value += d
			} else {
				total[k] = &Sample{Name: s.Name, Labels: s.Labels, Value: d}
			}
		}
	}
	out := make([]Sample, 0, len(total))
	for _, s := range total {
		out = append(out, *s)
	}
	return out
}

// sumBy adds the values of the samples called name, grouped by group.
func sumBy(samples []Sample, name string, group func(map[string]string) string) map[string]float64 {
	out := map[string]float64{}
	for _, s := range samples {
		if s.Name == name {
			out[group(s.Labels)] += s.Value
		}
	}
	return out
}

// histogramBuckets groups the _bucket deltas of a histogram into
// group -> upper bound -> cumulative count.
func histogramBuckets(samples []Sample, name string, group func(map[string]string) string) map[string]map[float64]float64 {
	out := map[string]map[float64]float64{}
	for _, s := range samples {
		if s.Name != name+"_bucket" {
			continue
		}
		le, err := strconv.ParseFloat(s.Labels["le"], 64)
		if err != nil {
			continue
		}
		g := group(s.Labels)
		if out[g] == nil {
			out[g] = map[float64]float64{}
		}
		out[g][le] += s.Value
	}
	return out
}

// histogramP95Bound returns the upper bound of the bucket that holds the 95th
// percentile.
// Use it for coarse histograms, where interpolating would invent precision.
func histogramP95Bound(buckets map[float64]float64) (float64, bool) {
	total := buckets[math.Inf(1)]
	if total <= 0 {
		return 0, false
	}
	bound := math.Inf(1)
	for le, count := range buckets {
		if count >= 0.95*total {
			bound = min(bound, le)
		}
	}
	return bound, true
}

// histogramQuantile estimates a quantile from cumulative buckets the way
// PromQL's histogram_quantile does. ok is false with no observations.
func histogramQuantile(q float64, buckets map[float64]float64) (float64, bool) {
	bounds := make([]float64, 0, len(buckets))
	for le := range buckets {
		bounds = append(bounds, le)
	}
	sort.Float64s(bounds)
	if len(bounds) == 0 || !math.IsInf(bounds[len(bounds)-1], 1) {
		return 0, false
	}
	total := buckets[bounds[len(bounds)-1]]
	if total <= 0 {
		return 0, false
	}
	rank := q * total
	lower, below := 0.0, 0.0
	for _, le := range bounds {
		c := buckets[le]
		if c >= rank && c > below {
			if math.IsInf(le, 1) {
				return lower, true
			}
			return lower + (le-lower)*(rank-below)/(c-below), true
		}
		lower, below = le, c
	}
	return lower, true
}
