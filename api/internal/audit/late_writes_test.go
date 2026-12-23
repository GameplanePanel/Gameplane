package audit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// holdChain occupies the single chain writer until the returned function or the
// test's cleanup releases it.
func holdChain(t *testing.T, a *Auditor) (release func()) {
	t.Helper()
	a.chain <- struct{}{}
	release = sync.OnceFunc(func() { <-a.chain })
	t.Cleanup(release)
	return release
}

// servePost runs one POST through the middleware and checks that the handler's
// response is kept.
func servePost(t *testing.T, a *Auditor, path string) {
	t.Helper()
	h := Middleware(a)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("status = %d, want 204", rec.Code)
	}
}

// waitLate reports whether the deferred events were written within d.
func waitLate(t *testing.T, a *Auditor, d time.Duration) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	return a.WaitLateWrites(ctx)
}

// A request that gets no turn at the chain writer is written later, and the
// webhook receives the stored row.
func TestMiddleware_DefersWriteWhenChainBusy(t *testing.T) {
	s := newStore(t)
	recv, url := newWebhookReceiver(t)
	sink := newDurableSink(url, s)
	a := New(s, WithWebhookSink(sink))
	startDurable(t, sink)
	release := holdChain(t, a)
	deferred, timedOut := chainCount(t, "insert", "deferred"), chainCount(t, "insert", "timeout")

	servePost(t, a, "/servers")

	if n := countEvents(t, s); n != 0 {
		t.Errorf("events while busy = %d, want 0", n)
	}
	if d := chainCount(t, "insert", "deferred") - deferred; d != 1 {
		t.Errorf("deferred delta = %v, want 1", d)
	}
	if d := chainCount(t, "insert", "timeout") - timedOut; d != 0 {
		t.Errorf("timeout delta = %v, want 0", d)
	}
	if waitLate(t, a, 50*time.Millisecond) {
		t.Error("WaitLateWrites = true while the writer is busy")
	}

	release()
	if !waitLate(t, a, 5*time.Second) {
		t.Fatal("deferred event was not written")
	}
	if n := countEvents(t, s); n != 1 {
		t.Errorf("events = %d, want 1", n)
	}
	p := recv.next(t)
	_, hasID := p["id"]
	if hash, _ := p["hash"].(string); p["path"] != "/servers" || !hasID || hash == "" {
		t.Errorf("payload = %v, want path /servers with id and hash", p)
	}
	res, err := a.Verify(t.Context())
	if err != nil || !res.OK {
		t.Errorf("Verify = %+v, %v, want OK", res, err)
	}
}

// Deferred events are written in the order their requests finished.
func TestMiddleware_LateWritesKeepOrder(t *testing.T) {
	s := newStore(t)
	a := New(s)
	release := holdChain(t, a)

	servePost(t, a, "/a")
	servePost(t, a, "/b")
	release()
	if !waitLate(t, a, 5*time.Second) {
		t.Fatal("deferred events were not written")
	}

	rows, err := s.DB.QueryContext(t.Context(), `SELECT path FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var paths []string
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatalf("scan row: %v", err)
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read rows: %v", err)
	}
	if !slices.Equal(paths, []string{"/a", "/b"}) {
		t.Errorf("paths = %v, want [/a /b]", paths)
	}
}

// With the late queue full the event is reported as a failed write and the
// response is unaffected.
func TestMiddleware_FullLateQueueFallsBack(t *testing.T) {
	a := New(newStore(t))
	holdChain(t, a)
	// A set idle channel stands for a running worker, so none is started.
	a.late.mu.Lock()
	a.late.idle = make(chan struct{})
	a.late.queue = make([]Event, lateWriteMax)
	a.late.mu.Unlock()
	t.Cleanup(func() {
		a.late.mu.Lock()
		defer a.late.mu.Unlock()
		a.late.queue, a.late.idle = nil, nil
	})
	deferred, timedOut := chainCount(t, "insert", "deferred"), chainCount(t, "insert", "timeout")

	servePost(t, a, "/servers")

	if d := chainCount(t, "insert", "deferred") - deferred; d != 0 {
		t.Errorf("deferred delta = %v, want 0", d)
	}
	if d := chainCount(t, "insert", "timeout") - timedOut; d != 1 {
		t.Errorf("timeout delta = %v, want 1", d)
	}
	a.late.mu.Lock()
	defer a.late.mu.Unlock()
	if n := len(a.late.queue); n != lateWriteMax {
		t.Errorf("queued = %d, want %d", n, lateWriteMax)
	}
}

// WriteSync callers still see a busy writer as an error; nothing is queued.
func TestWriteSync_StillFailsWhenChainBusy(t *testing.T) {
	a := New(newStore(t))
	holdChain(t, a)

	err := a.WriteSync(t.Context(), http.MethodPost, "/servers", "", "", http.StatusOK)

	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, errChainBusy) {
		t.Errorf("WriteSync = %v, want a deadline and busy-writer error", err)
	}
	a.late.mu.Lock()
	defer a.late.mu.Unlock()
	if n := len(a.late.queue); n != 0 {
		t.Errorf("queued = %d, want 0", n)
	}
}

// With nothing deferred there is nothing to wait for.
func TestWaitLateWrites_IdleReturnsTrue(t *testing.T) {
	if !New(newStore(t)).WaitLateWrites(t.Context()) {
		t.Error("WaitLateWrites = false on a fresh auditor")
	}
}
