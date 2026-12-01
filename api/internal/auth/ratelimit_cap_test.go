package auth

import (
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

// The bucket map never holds more than maxBuckets keys, however many distinct
// keys arrive (F12).
func TestTokenBucket_CapsBucketCount(t *testing.T) {
	b := namedBucket("test_cap_count", 0, 3)
	b.maxBuckets = 5
	// The metric series are package-wide, so compare deltas: a repeated run
	// (-count=2) starts from the previous run's values.
	pop0, ev0 := testutil.ToFloat64(b.population), testutil.ToFloat64(b.evictions)
	t.Cleanup(func() { b.population.Sub(float64(len(b.buckets))) })
	for i := 0; i < 50; i++ {
		b.Allow("k" + strconv.Itoa(i))
	}
	if n := len(b.buckets); n != 5 {
		t.Fatalf("bucket count = %d; want 5", n)
	}
	if got := testutil.ToFloat64(b.population) - pop0; got != 5 {
		t.Fatalf("population gauge grew by %v; want 5", got)
	}
	if got := testutil.ToFloat64(b.evictions) - ev0; got != 45 {
		t.Fatalf("evictions counter grew by %v; want 45", got)
	}
}

// At the cap the least recently used key is evicted: a key touched recently
// keeps its drained bucket, so a flood of new keys cannot reset its budget
// before quieter keys go.
func TestTokenBucket_EvictsLeastRecentlyUsed(t *testing.T) {
	b := namedBucket("test_cap_lru", 0, 1)
	b.maxBuckets = 3
	if !b.Allow("target") {
		t.Fatal("first call for target denied")
	}
	b.Allow("a")
	b.Allow("b")
	// Touch target again (denied, burst spent) so it becomes the newest.
	if b.Allow("target") {
		t.Fatal("second call for target allowed; want the burst spent")
	}
	b.Allow("c") // evicts "a", the oldest
	if _, ok := b.buckets["a"]; ok {
		t.Fatal(`"a" kept; want it evicted as least recently used`)
	}
	if _, ok := b.buckets["target"]; !ok {
		t.Fatal("recently used target evicted")
	}
	if b.Allow("target") {
		t.Fatal("target allowed after eviction of another key; want its drained bucket kept")
	}
}

// An evicted key comes back with a full bucket.
func TestTokenBucket_EvictedKeyStartsFull(t *testing.T) {
	b := namedBucket("test_cap_full", 0, 1)
	b.maxBuckets = 1
	if !b.Allow("x") {
		t.Fatal("first call denied")
	}
	b.Allow("y") // evicts x
	if !b.Allow("x") {
		t.Fatal("evicted key denied; want a fresh bucket")
	}
}

// GC removes stale buckets from the recency list as well as the map, so the
// list and the map stay in step for later evictions.
func TestTokenBucket_GCKeepsRecencyListInStep(t *testing.T) {
	b := namedBucket("test_cap_gc", 1, 1)
	b.maxBuckets = 2
	ev0 := testutil.ToFloat64(b.evictions)
	b.Allow("stale")
	b.Allow("live")
	b.mu.Lock()
	b.lastGC = b.lastGC.Add(-10 * time.Minute)
	b.buckets["stale"].lastUpdate = b.buckets["stale"].lastUpdate.Add(-10 * time.Minute)
	b.mu.Unlock()
	b.Allow("new") // GC drops stale; no eviction needed
	if _, ok := b.buckets["live"]; !ok {
		t.Fatal("live bucket evicted; want only the stale one dropped")
	}
	if got := testutil.ToFloat64(b.evictions) - ev0; got != 0 {
		t.Fatalf("evictions grew by %v; want 0", got)
	}
	n := 0
	for e := b.oldest; e != nil; e = e.newer {
		n++
		if b.buckets[e.key] != e {
			t.Fatalf("list entry %q not in the map", e.key)
		}
	}
	if n != len(b.buckets) {
		t.Fatalf("list length %d, map length %d", n, len(b.buckets))
	}
}
