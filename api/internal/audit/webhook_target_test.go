package audit

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// movingTarget is a receiver that a test can set and take away.
type movingTarget struct{ value atomic.Pointer[WebhookTarget] }

func (m *movingTarget) set(url, auth string) { m.value.Store(&WebhookTarget{URL: url, Auth: auth}) }
func (m *movingTarget) remove()              { m.value.Store(nil) }

func (m *movingTarget) current() WebhookTarget {
	if target := m.value.Load(); target != nil {
		return *target
	}
	return WebhookTarget{}
}

func newFollowingSink(target *movingTarget, store *db.Store) *WebhookSink {
	s := NewFollowingWebhookSink(target.current, store)
	s.tuning = newDurableSink("", store).tuning
	return s
}

// The first receiver gets what is recorded after it appeared, not the history,
// and an install without one keeps no position that would hold rows back.
func TestFollowingWebhook_FirstReceiverStartsWithNewEvents(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	target := &movingTarget{}
	sink := newFollowingSink(target, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	writeAudit(t, a, "/before")
	if _, ok, err := store.ConfigValue(t.Context(), webhookCursorKey); err != nil || ok {
		t.Fatalf("position without a receiver: ok=%v err=%v, want none", ok, err)
	}

	target.set(url, "")
	recv.none(t, 100*time.Millisecond)
	writeAudit(t, a, "/after")
	if p := recv.next(t); p["path"] != "/after" {
		t.Errorf("accepted = %v, want /after", p["path"])
	}
	recv.none(t, 100*time.Millisecond)
}

// Events recorded while the receiver is away wait, and are sent in order once
// one is back, at its new address.
func TestFollowingWebhook_SendsWhatWaitedWhileAway(t *testing.T) {
	first, firstURL := newWebhookReceiver(t)
	second, secondURL := newWebhookReceiver(t)
	store := newStore(t)
	target := &movingTarget{}
	target.set(firstURL, "")
	sink := newFollowingSink(target, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	writeAudit(t, a, "/one")
	first.next(t)

	target.remove()
	writeAudit(t, a, "/two")
	writeAudit(t, a, "/three")
	first.none(t, 100*time.Millisecond)

	target.set(secondURL, "")
	for _, want := range []string{"/two", "/three"} {
		if p := second.next(t); p["path"] != want {
			t.Errorf("accepted = %v, want %s", p["path"], want)
		}
	}
	first.none(t, 50*time.Millisecond)
}

// A receiver that goes away in the middle of the retries of one event ends
// them, and the event is still sent later.
func TestFollowingWebhook_StopsRetryingAReceiverThatWent(t *testing.T) {
	down, downURL := newWebhookReceiver(t, 503, 503, 503, 503, 503, 503, 503, 503, 503, 503)
	up, upURL := newWebhookReceiver(t)
	store := newStore(t)
	target := &movingTarget{}
	target.set(downURL, "")
	sink := newFollowingSink(target, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	writeAudit(t, a, "/waiting")
	deadline := time.Now().Add(5 * time.Second)
	for down.attempts() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first receiver was never tried")
		}
		time.Sleep(time.Millisecond)
	}
	target.remove()
	time.Sleep(50 * time.Millisecond) // lets an attempt already on its way end
	tried := down.attempts()
	time.Sleep(100 * time.Millisecond)
	if got := down.attempts(); got != tried {
		t.Errorf("attempts = %d after the receiver went, want %d", got, tried)
	}

	target.set(upURL, "")
	if p := up.next(t); p["path"] != "/waiting" {
		t.Errorf("accepted = %v, want /waiting", p["path"])
	}
}

// Without a receiver, retention deletes rows as if there were no webhook, and
// an event that has no row is not kept in memory.
func TestFollowingWebhook_HoldsNothingWithoutAReceiver(t *testing.T) {
	_, url := newWebhookReceiver(t)
	store := newStore(t)
	target := &movingTarget{}
	target.set(url, "")
	sink := newFollowingSink(target, store)
	a := New(store, WithWebhookSink(sink))
	writeAudit(t, a, "/one") // creates the position; the worker is not running

	target.remove()
	if got := len(a.durableSinks()); got != 0 {
		t.Errorf("sinks that hold rows = %d, want 0", got)
	}
	a.notifyWebhook(Event{TS: "2026-11-30T00:00:00Z", Actor: "root", Method: http.MethodPost, Path: "/unstored", Status: 500}, false)
	if got := len(sink.ch); got != 0 {
		t.Errorf("buffered events = %d, want 0", got)
	}

	target.set(url, "")
	if got := len(a.durableSinks()); got != 1 {
		t.Errorf("sinks that hold rows = %d with a receiver, want 1", got)
	}
}

// A receiver that is installed but cannot get events for a while, for example
// without its token, still holds the rows it has not got. Once it is
// uninstalled it holds none.
func TestFollowingWebhook_HoldsRowsForAReceiverThatWaits(t *testing.T) {
	_, url := newWebhookReceiver(t)
	store := newStore(t)
	target := &movingTarget{}
	target.set(url, "")
	sink := newFollowingSink(target, store)
	a := New(store, WithWebhookSink(sink))
	writeAudit(t, a, "/one") // creates the position; the worker is not running

	target.value.Store(&WebhookTarget{Waiting: true})
	if sink.active() {
		t.Error("the sink sends to a receiver that waits")
	}
	if got := len(a.durableSinks()); got != 1 {
		t.Errorf("sinks that hold rows = %d while the receiver waits, want 1", got)
	}
	target.remove()
	if got := len(a.durableSinks()); got != 0 {
		t.Errorf("sinks that hold rows = %d after the uninstall, want 0", got)
	}
}

func TestFollowingWebhook_SendsTheTargetsToken(t *testing.T) {
	seen := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		seen <- r.Header.Get("Authorization")
	}))
	t.Cleanup(srv.Close)
	store := newStore(t)
	target := &movingTarget{}
	target.set(srv.URL, "Bearer generated")
	sink := newFollowingSink(target, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	writeAudit(t, a, "/one")
	select {
	case got := <-seen:
		if got != "Bearer generated" {
			t.Errorf("Authorization = %q, want the target's token", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event was not sent")
	}
}
