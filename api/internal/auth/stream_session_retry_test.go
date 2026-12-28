package auth

import (
	"context"
	"testing"
)

func TestRetryStreamCheck(t *testing.T) {
	tick := context.WithValue(t.Context(), streamTickKey{}, true)
	for name, tc := range map[string]struct {
		ctx     context.Context
		results []bool
		want    bool
	}{
		"passes at once":           {tick, []bool{true}, true},
		"one failed read recovers": {tick, []bool{false, true}, true},
		"lost access closes":       {tick, []bool{false, false}, false},
		"admission never retries":  {t.Context(), []bool{false}, false},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			got := RetryStreamCheck(tc.ctx, func() bool {
				calls++
				return tc.results[calls-1]
			})
			if got != tc.want || calls != len(tc.results) {
				t.Errorf("got %v after %d calls, want %v after %d", got, calls, tc.want, len(tc.results))
			}
		})
	}
}

func TestRetryStreamCheckKeepsDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), streamTickKey{}, true))
	defer cancel()
	calls := 0
	if RetryStreamCheck(ctx, func() bool {
		calls++
		cancel()
		return false
	}) {
		t.Error("an expired check kept the stream open")
	}
	if calls != 1 {
		t.Errorf("check ran %d times after its deadline, want 1", calls)
	}
}
