package probecli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/test/e2e/internal/protocol/joindepth"
)

func TestRunRetriesUntilTheServerAnswers(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	calls := 0
	v := run(ctx, "server:1", time.Second, func(context.Context, string) (joindepth.JoinDepth, string, error) {
		calls++
		if calls == 1 {
			return unknownDepth, "", errors.New("booting")
		}
		return joindepth.JOINED, "spawned", nil
	})
	if v.Err != nil || v.ReachedDepth != joindepth.JOINED || calls != 2 {
		t.Fatalf("verdict = %+v after %d calls, want JOINED after 2", v, calls)
	}
	if code := joindepth.ExitCodeFromVerdict(v, joindepth.JOINED, false); code != 0 {
		t.Errorf("exit code = %d, want 0", code)
	}
}

func TestRunReportsAnUnreachableServer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	v := run(ctx, "server:1", time.Second, func(context.Context, string) (joindepth.JoinDepth, string, error) {
		return unknownDepth, "", errors.New("connection refused")
	})
	if v.Err == nil || v.ReachedDepth != unknownDepth {
		t.Fatalf("verdict = %+v, want an unknown depth and an error", v)
	}
	// 3 is the transport failure code; the negative control passes on it.
	if code := joindepth.ExitCodeFromVerdict(v, joindepth.JOINED, false); code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	if code := joindepth.ExitCodeFromVerdict(v, joindepth.JOINED, true); code != 0 {
		t.Errorf("negative control exit code = %d, want 0", code)
	}
}

func TestRunKeepsARefusal(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	v := run(ctx, "server:1", time.Second, func(context.Context, string) (joindepth.JoinDepth, string, error) {
		return joindepth.QUERY, "", errors.New("refused: login\ttimeout")
	})
	if v.Err != nil || v.ReachedDepth != joindepth.QUERY || v.Detail != "server answered, but: refused: login timeout" {
		t.Fatalf("verdict = %+v, want QUERY with the refusal", v)
	}
	// 2 is the code for a live server that did not let the player in.
	if code := joindepth.ExitCodeFromVerdict(v, joindepth.JOINED, false); code != 2 {
		t.Errorf("exit code = %d, want 2", code)
	}
}
