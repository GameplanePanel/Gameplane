package main

import (
	"math"
	"slices"
)

const (
	verdictSteady  = "steady"
	verdictGrowing = "GROWING"
	verdictUnknown = "too few checkpoints"

	// minTrendPoints is the fewest checkpoints, after the warm-up, that a
	// verdict is based on.
	minTrendPoints = 5
)

// Limit is how much a reading may rise over a run before it counts as growth.
// Both parts must be exceeded.
type Limit struct {
	Absolute float64 `json:"absolute"`
	Share    float64 `json:"share"` // of the median
}

// Trend describes how one reading developed over the checkpoints.
type Trend struct {
	Name    string  `json:"name"`
	First   float64 `json:"first"` // first checkpoint after the warm-up
	Last    float64 `json:"last"`
	Max     float64 `json:"max"`
	PerHour float64 `json:"perHour"`
	Growth  float64 `json:"growth"` // fitted rise over the judged checkpoints
	Limit   Limit   `json:"limit"`
	Verdict string  `json:"verdict"`
}

func medianOf(values []float64) float64 {
	s := slices.Clone(values)
	slices.Sort(s)
	return percentile(s, 0.5)
}

// judge fits a line through the checkpoints (hours, values), leaving out the
// first quarter as warm-up. The slope is the median of all pairwise slopes, so
// one outlier does not decide it. Growth also needs most pairs to rise: a
// reading that jumps up and down is noise, not a leak.
func judge(name string, hours, values []float64, limit Limit) Trend {
	t := Trend{Name: name, Limit: limit, Verdict: verdictUnknown}
	if len(values) == 0 || len(hours) != len(values) {
		return t
	}
	skip := (len(values) + 3) / 4
	if len(values) == 1 {
		skip = 0
	}
	hours, values = hours[skip:], values[skip:]
	n := len(values)
	t.First, t.Last, t.Max = values[0], values[n-1], slices.Max(values)
	var slopes []float64
	rising := 0
	for i := range n {
		for j := i + 1; j < n; j++ {
			if hours[j] <= hours[i] {
				continue
			}
			d := values[j] - values[i]
			slopes = append(slopes, d/(hours[j]-hours[i]))
			switch {
			case d > 0:
				rising++
			case d < 0:
				rising--
			}
		}
	}
	if len(slopes) == 0 {
		return t
	}
	t.PerHour = medianOf(slopes)
	t.Growth = t.PerHour * (hours[n-1] - hours[0])
	if n < minTrendPoints {
		return t
	}
	allowed := math.Max(limit.Absolute, limit.Share*math.Abs(medianOf(values)))
	if t.Growth > allowed && float64(rising) >= 0.5*float64(len(slopes)) {
		t.Verdict = verdictGrowing
	} else {
		t.Verdict = verdictSteady
	}
	return t
}
