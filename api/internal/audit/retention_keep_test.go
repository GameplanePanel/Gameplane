package audit

import (
	"testing"
	"time"
)

// With the keep-undelivered policy, retention removes only rows the webhook
// already delivered and counts the kept ones as retained, not dropped (review
// 3, F17).
func TestDurableWebhook_PruneKeepsUndeliveredWhenAsked(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink), WithRetentionKeepUndelivered(true))

	stop := startDurable(t, sink)
	writeAudit(t, a, "/delivered")
	recv.next(t)
	// The receiver sees the row before the sink saves its position: wait for
	// the saved position so stop() cannot cancel an unsaved delivery.
	deadline := time.Now().Add(5 * time.Second)
	for storedCursor(t, store).LastID == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the webhook position was not saved")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	writeAudit(t, a, "/waiting-1")
	writeAudit(t, a, "/waiting-2")

	droppedBefore := counterValue(t, "dropped")
	retainedBefore := counterValue(t, "retained")
	deleted, err := a.Prune(t.Context(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != 1 {
		t.Errorf("deleted = %d, want 1 (the delivered row only)", deleted)
	}
	if got := counterValue(t, "dropped") - droppedBefore; got != 0 {
		t.Errorf("dropped delta = %v, want 0", got)
	}
	if got := counterValue(t, "retained") - retainedBefore; got != 2 {
		t.Errorf("retained delta = %v, want 2", got)
	}
	var left int
	if err := store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM audit_events WHERE path LIKE '/waiting-%'`).Scan(&left); err != nil {
		t.Fatalf("count rows: %v", err)
	}
	if left != 2 {
		t.Errorf("undelivered rows left = %d, want 2", left)
	}
	res, err := a.Verify(t.Context())
	if err != nil || !res.OK {
		t.Errorf("Verify after a partial prune = %+v, %v; want ok", res, err)
	}
}

// The policy has no effect without a durable webhook sink.
func TestPruneKeepUndeliveredWithoutWebhook(t *testing.T) {
	store := newStore(t)
	a := New(store, WithRetentionKeepUndelivered(true))
	writeAudit(t, a, "/one")
	writeAudit(t, a, "/two")
	deleted, err := a.Prune(t.Context(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != 2 {
		t.Errorf("deleted = %d, want 2", deleted)
	}
}
