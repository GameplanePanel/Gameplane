package main

import (
	"crypto/rand"
	"math"
	"math/big"
	"sort"
	"time"
)

// Dist summarises a set of samples.
type Dist struct {
	Count int     `json:"count"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	Max   float64 `json:"max"`
}

// percentile returns the q-quantile (0..1) of sorted values, interpolating
// linearly between neighbours. It returns 0 for an empty slice.
func percentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	pos := math.Max(0, math.Min(1, q)) * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return sorted[lo] + (sorted[hi]-sorted[lo])*(pos-float64(lo))
}

func distOf(values []float64) Dist {
	s := append([]float64(nil), values...)
	sort.Float64s(s)
	d := Dist{Count: len(s), P50: percentile(s, 0.5), P95: percentile(s, 0.95)}
	if len(s) > 0 {
		d.Max = s[len(s)-1]
	}
	return d
}

// jitter returns a random duration in [0, limit).
func jitter(limit time.Duration) time.Duration {
	if limit <= 0 {
		return 0
	}
	return time.Duration(randInt(int64(limit)))
}

// randInt returns a random value in [0, n); 0 when n <= 0.
func randInt(n int64) int64 {
	if n <= 0 {
		return 0
	}
	v, err := rand.Int(rand.Reader, big.NewInt(n))
	if err != nil {
		return 0
	}
	return v.Int64()
}
