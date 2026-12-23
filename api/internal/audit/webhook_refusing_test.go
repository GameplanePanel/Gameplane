package audit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newPickyReceiver returns a receiver that answers status to every event whose
// path refuses picks and 204 to the others. refuses runs under the receiver's
// lock, once per attempt, in order.
func newPickyReceiver(t *testing.T, status int, refuses func(path string) bool) (*webhookReceiver, string) {
	t.Helper()
	r := &webhookReceiver{accepted: make(chan map[string]any, 64)}
	answer := func(p map[string]any) int {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.bodies = append(r.bodies, p)
		path, _ := p["path"].(string)
		if refuses(path) {
			return status
		}
		return http.StatusNoContent
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var event map[string]any
		_ = json.NewDecoder(req.Body).Decode(&event)
		code := answer(event)
		w.WriteHeader(code)
		if code == http.StatusNoContent {
			r.accepted <- event
		}
	}))
	t.Cleanup(srv.Close)
	return r, srv.URL
}

// waitUntil polls until done reports true.
func waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A receiver that refuses everything loses nothing: the position stays before
// the refused rows and all of them arrive, in order, once it is repaired.
func TestDurableWebhook_KeepsRowsWhileReceiverRefusesAll(t *testing.T) {
	var repaired atomic.Bool
	healthy := false
	recv, url := newPickyReceiver(t, http.StatusBadRequest, func(path string) bool {
		// The repair takes effect at the start of a pass, so the order of
		// accepted events does not depend on timing.
		if path == "/row-1" && repaired.Load() {
			healthy = true
		}
		return !healthy
	})
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	paths := []string{"/row-1", "/row-2", "/row-3"}
	for _, path := range paths {
		writeAudit(t, a, path)
	}
	var first int64
	if err := store.DB.QueryRowContext(t.Context(), `SELECT MIN(id) FROM audit_events`).Scan(&first); err != nil {
		t.Fatalf("read first row: %v", err)
	}

	failed, rejected := counterValue(t, "failed"), counterValue(t, "rejected")
	startDurable(t, sink)
	waitUntil(t, "two full passes", func() bool { return recv.attempts() >= 6 })

	if cur := storedCursor(t, store); cur.LastID >= first {
		t.Errorf("lastID = %d, want before the first row (%d)", cur.LastID, first)
	}
	if d := counterValue(t, "rejected") - rejected; d != 0 {
		t.Errorf("rejected delta = %v, want 0", d)
	}
	if d := counterValue(t, "failed") - failed; d < 3 {
		t.Errorf("failed delta = %v, want at least 3", d)
	}

	repaired.Store(true)
	for _, path := range paths {
		if p := recv.next(t); p["path"] != path {
			t.Errorf("accepted = %v, want %s", p["path"], path)
		}
	}
	waitCursor(t, store)
	if d := counterValue(t, "rejected") - rejected; d != 0 {
		t.Errorf("rejected delta after repair = %v, want 0", d)
	}
}

// A run of refused rows longer than one pass tries does not stop delivery: a
// later accepted row proves them bad and each is skipped.
func TestDurableWebhook_SkipsLongRunOfRefusedRows(t *testing.T) {
	recv, url := newPickyReceiver(t, http.StatusRequestEntityTooLarge, func(path string) bool {
		return strings.HasPrefix(path, "/bad-")
	})
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	for i := 1; i <= 12; i++ {
		writeAudit(t, a, fmt.Sprintf("/bad-%02d", i))
	}
	writeAudit(t, a, "/good")

	rejected := counterValue(t, "rejected")
	startDurable(t, sink)

	if p := recv.next(t); p["path"] != "/good" {
		t.Errorf("accepted = %v, want /good", p["path"])
	}
	waitCursor(t, store)
	recv.none(t, 100*time.Millisecond)
	if d := counterValue(t, "rejected") - rejected; d != 12 {
		t.Errorf("rejected delta = %v, want 12", d)
	}
}

// A refused newest row is kept until a later row is accepted, and only then
// skipped.
func TestDurableWebhook_RefusedNewestRowWaitsForNextRow(t *testing.T) {
	recv, url := newRefusingReceiver(t, "/bad", http.StatusBadRequest)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	writeAudit(t, a, "/bad")
	var bad int64
	if err := store.DB.QueryRowContext(t.Context(), `SELECT id FROM audit_events`).Scan(&bad); err != nil {
		t.Fatalf("read row: %v", err)
	}

	rejected := counterValue(t, "rejected")
	startDurable(t, sink)
	waitUntil(t, "a second attempt", func() bool { return recv.attempts() >= 2 })

	if cur := storedCursor(t, store); cur.LastID >= bad {
		t.Errorf("lastID = %d, want before the refused row (%d)", cur.LastID, bad)
	}
	if d := counterValue(t, "rejected") - rejected; d != 0 {
		t.Errorf("rejected delta = %v, want 0", d)
	}

	writeAudit(t, a, "/good")
	if p := recv.next(t); p["path"] != "/good" {
		t.Errorf("accepted = %v, want /good", p["path"])
	}
	waitCursor(t, store)
	if d := counterValue(t, "rejected") - rejected; d != 1 {
		t.Errorf("rejected delta = %v, want 1", d)
	}
}
