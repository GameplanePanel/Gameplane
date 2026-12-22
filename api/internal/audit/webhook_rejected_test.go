package audit

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// newRefusingReceiver returns a receiver that answers every attempt to deliver
// the event with this path with status, and accepts all others with 204.
func newRefusingReceiver(t *testing.T, path string, status int) (*webhookReceiver, string) {
	t.Helper()
	r := &webhookReceiver{accepted: make(chan map[string]any, 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(req.Body).Decode(&p)
		r.mu.Lock()
		r.bodies = append(r.bodies, p)
		r.mu.Unlock()
		if p["path"] == path {
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		r.accepted <- p
	}))
	t.Cleanup(srv.Close)
	return r, srv.URL
}

// waitCursor waits until the saved delivery position reaches the newest
// stored row. The position is written after the receiver has answered, so it
// can lag the delivery the test already saw.
func waitCursor(t *testing.T, store *db.Store) {
	t.Helper()
	var newest int64
	if err := store.DB.QueryRowContext(t.Context(), `SELECT MAX(id) FROM audit_events`).Scan(&newest); err != nil {
		t.Fatalf("read newest row: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		cur := storedCursor(t, store)
		if cur.LastID == newest {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("lastID = %d, want %d (the newest row)", cur.LastID, newest)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// attemptedPaths returns the event path of every delivery attempt, in order.
func attemptedPaths(r *webhookReceiver) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := make([]string, 0, len(r.bodies))
	for _, b := range r.bodies {
		paths = append(paths, fmt.Sprint(b["path"]))
	}
	return paths
}

// A row the receiver answers with 400 or 413 can never be accepted: it is
// tried once, counted as rejected and skipped, and later rows still arrive.
// The counters are global, so these subtests compare deltas and do not run in
// parallel.
func TestDurableWebhook_SkipsRefusedRow(t *testing.T) {
	for _, status := range []int{http.StatusRequestEntityTooLarge, http.StatusBadRequest} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			recv, url := newRefusingReceiver(t, "/row-2", status)
			store := newStore(t)
			sink := newDurableSink(url, store)
			a := New(store, WithWebhookSink(sink))
			writeAudit(t, a, "/row-1")
			writeAudit(t, a, "/row-2")
			writeAudit(t, a, "/row-3")

			sent, failed, rejected := counterValue(t, "sent"), counterValue(t, "failed"), counterValue(t, "rejected")
			startDurable(t, sink)

			if p := recv.next(t); p["path"] != "/row-1" {
				t.Errorf("first accepted = %v, want /row-1", p["path"])
			}
			if p := recv.next(t); p["path"] != "/row-3" {
				t.Errorf("second accepted = %v, want /row-3", p["path"])
			}
			waitCursor(t, store)
			recv.none(t, 100*time.Millisecond)

			if got, want := fmt.Sprint(attemptedPaths(recv)), "[/row-1 /row-2 /row-3]"; got != want {
				t.Errorf("attempts = %s, want %s", got, want)
			}
			if d := counterValue(t, "rejected") - rejected; d != 1 {
				t.Errorf("rejected delta = %v, want 1", d)
			}
			if d := counterValue(t, "failed") - failed; d != 0 {
				t.Errorf("failed delta = %v, want 0", d)
			}
			if d := counterValue(t, "sent") - sent; d != 2 {
				t.Errorf("sent delta = %v, want 2", d)
			}
		})
	}
}

// Other client errors say nothing about the event itself (a wrong token, a
// rate limit), so the row is retried and later rows wait behind it.
func TestDurableWebhook_RetriesOtherClientErrors(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			recv, url := newWebhookReceiver(t, status, status, status)
			store := newStore(t)
			sink := newDurableSink(url, store)
			a := New(store, WithWebhookSink(sink))
			writeAudit(t, a, "/row-1")
			writeAudit(t, a, "/row-2")

			failed, rejected := counterValue(t, "failed"), counterValue(t, "rejected")
			startDurable(t, sink)

			if p := recv.next(t); p["path"] != "/row-1" {
				t.Errorf("first accepted = %v, want /row-1", p["path"])
			}
			if p := recv.next(t); p["path"] != "/row-2" {
				t.Errorf("second accepted = %v, want /row-2", p["path"])
			}
			waitCursor(t, store)

			if got, want := fmt.Sprint(attemptedPaths(recv)), "[/row-1 /row-1 /row-1 /row-1 /row-2]"; got != want {
				t.Errorf("attempts = %s, want %s", got, want)
			}
			if d := counterValue(t, "failed") - failed; d != 3 {
				t.Errorf("failed delta = %v, want 3", d)
			}
			if d := counterValue(t, "rejected") - rejected; d != 0 {
				t.Errorf("rejected delta = %v, want 0", d)
			}
		})
	}
}
