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
	// A later half this long is judged by itself as well.
	minHalfPoints = 4
	// significantZ is the Mann-Kendall score from which a rise is no accident.
	significantZ = 3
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

// fit describes the direction of a series. The slope is the median of all
// pairwise slopes, so one outlier does not decide it. rising is the number of
// pairs that go up minus those that go down.
type fit struct {
	perHour float64
	rising  int
	pairs   int
	growth  float64 // slope times the length of the series
}

func fitOf(hours, values []float64) fit {
	var f fit
	var slopes []float64
	n := len(values)
	for i := range n {
		for j := i + 1; j < n; j++ {
			if hours[j] <= hours[i] {
				continue
			}
			d := values[j] - values[i]
			slopes = append(slopes, d/(hours[j]-hours[i]))
			switch {
			case d > 0:
				f.rising++
			case d < 0:
				f.rising--
			}
		}
	}
	f.pairs = len(slopes)
	if f.pairs > 0 {
		f.perHour = medianOf(slopes)
		f.growth = f.perHour * (hours[n-1] - hours[0])
	}
	return f
}

// clearlyRising tells a trend from noise: most pairs rise, or, for long
// noisy series, the Mann-Kendall score is significant.
func (f fit) clearlyRising(n int) bool {
	if f.pairs == 0 {
		return false
	}
	z := float64(f.rising) / math.Sqrt(float64(n*(n-1)*(2*n+5))/18)
	return float64(f.rising) >= 0.5*float64(f.pairs) || z >= significantZ
}

// judge looks at the checkpoints (hours, values) after the first quarter,
// which is warm-up. A reading is growing when it rose by more than the limit,
// clearly, and was still rising in the later half: a single step up to a new
// level is not a leak. A rise that only begins in the later half counts too.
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
	whole := fitOf(hours, values)
	t.PerHour, t.Growth = whole.perHour, whole.growth
	if n < minTrendPoints {
		return t
	}
	allowed := math.Max(limit.Absolute, limit.Share*math.Abs(medianOf(values)))
	t.Verdict = verdictSteady
	half := n / 2
	late := fitOf(hours[half:], values[half:])
	judgeLate := n-half >= minHalfPoints
	switch {
	case whole.growth > allowed && whole.clearlyRising(n) && (!judgeLate || late.rising > 0):
		t.Verdict = verdictGrowing
	case judgeLate && late.growth > allowed && late.clearlyRising(n-half):
		t.Verdict = verdictGrowing
		t.PerHour, t.Growth = late.perHour, late.growth
	}
	return t
}
