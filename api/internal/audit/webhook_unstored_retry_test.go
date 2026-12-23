package audit

import (
	"net/http"
	"testing"
	"time"
)

// unstoredEvent is an event whose database write failed, so it has no row.
func unstoredEvent() Event {
	return Event{TS: "2026-12-23T00:00:00Z", Actor: "root", Method: http.MethodPost, Path: "/unstored", Status: 500}
}

// An event without a stored row is retried until the receiver accepts it.
func TestDurableWebhook_UnstoredEventIsRetried(t *testing.T) {
	recv, url := newWebhookReceiver(t, http.StatusServiceUnavailable, http.StatusServiceUnavailable)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	a.notifyWebhook(unstoredEvent(), false)

	p := recv.next(t)
	if p["path"] != "/unstored" {
		t.Errorf("accepted = %v, want /unstored", p["path"])
	}
	if n := recv.attempts(); n != 3 {
		t.Errorf("attempts = %d, want 3", n)
	}
	if _, ok := p["id"]; ok {
		t.Errorf("payload has id for an event without a row: %v", p)
	}
}

// A refused event without a stored row is counted as rejected and not retried.
func TestDurableWebhook_UnstoredRefusedEventIsDropped(t *testing.T) {
	recv, url := newRefusingReceiver(t, "/unstored", http.StatusBadRequest)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	rejected := counterValue(t, "rejected")
	startDurable(t, sink)

	a.notifyWebhook(unstoredEvent(), false)

	waitUntil(t, "the rejection", func() bool { return counterValue(t, "rejected")-rejected == 1 })
	time.Sleep(100 * time.Millisecond)
	if n := recv.attempts(); n != 1 {
		t.Errorf("attempts = %d, want 1", n)
	}
}
