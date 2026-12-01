package audit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// webhookReceiver records every delivery and answers with the next status in
// statuses (200 once they run out).
type webhookReceiver struct {
	mu       sync.Mutex
	statuses []int
	bodies   []map[string]any
	keys     []string
	accepted chan map[string]any
}

func newWebhookReceiver(t *testing.T, statuses ...int) (*webhookReceiver, string) {
	t.Helper()
	r := &webhookReceiver{statuses: statuses, accepted: make(chan map[string]any, 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var p map[string]any
		_ = json.NewDecoder(req.Body).Decode(&p)
		r.mu.Lock()
		status := http.StatusOK
		if len(r.statuses) > 0 {
			status, r.statuses = r.statuses[0], r.statuses[1:]
		}
		r.bodies = append(r.bodies, p)
		r.keys = append(r.keys, req.Header.Get("Idempotency-Key"))
		r.mu.Unlock()
		w.WriteHeader(status)
		if status < 300 {
			r.accepted <- p
		}
	}))
	t.Cleanup(srv.Close)
	return r, srv.URL
}

func (r *webhookReceiver) attempts() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.bodies)
}

func (r *webhookReceiver) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case p := <-r.accepted:
		return p
	case <-time.After(5 * time.Second):
		t.Fatal("webhook did not receive the event")
		return nil
	}
}

func (r *webhookReceiver) none(t *testing.T, wait time.Duration) {
	t.Helper()
	select {
	case p := <-r.accepted:
		t.Fatalf("unexpected delivery: %v", p)
	case <-time.After(wait):
	}
}

// newDurableSink returns a durable sink with test-sized timings.
func newDurableSink(url string, store *db.Store) *WebhookSink {
	s := NewDurableWebhookSink(url, "", store)
	s.tuning = webhookTuning{
		lease: 30 * time.Second, poll: 20 * time.Millisecond,
		backoffMin: 5 * time.Millisecond, backoffMax: 20 * time.Millisecond,
	}
	return s
}

func startDurable(t *testing.T, s *WebhookSink) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Start(ctx); close(done) }()
	stop := func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func writeAudit(t *testing.T, a *Auditor, path string) {
	t.Helper()
	if err := a.WriteSync(t.Context(), http.MethodPost, path, "", "", http.StatusOK); err != nil {
		t.Fatalf("WriteSync %s: %v", path, err)
	}
}

func storedCursor(t *testing.T, store *db.Store) webhookCursor {
	t.Helper()
	raw, ok, err := store.ConfigValue(t.Context(), webhookCursorKey)
	if err != nil || !ok {
		t.Fatalf("read cursor: ok=%v err=%v", ok, err)
	}
	var cur webhookCursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		t.Fatalf("decode cursor: %v", err)
	}
	return cur
}

// A stored row reaches the receiver with its row id and chain hash, and the
// hash is repeated as the Idempotency-Key header.
func TestDurableWebhook_DeliversRowWithIDAndHash(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	writeAudit(t, a, "/servers/alpha")

	var id int64
	var hash string
	if err := store.DB.QueryRowContext(t.Context(), `SELECT id, hash FROM audit_events`).Scan(&id, &hash); err != nil {
		t.Fatalf("read row: %v", err)
	}
	p := recv.next(t)
	if p["path"] != "/servers/alpha" || p["id"] != float64(id) || p["hash"] != hash || hash == "" {
		t.Errorf("payload = %v, want id %d and hash %q", p, id, hash)
	}
	recv.mu.Lock()
	key := recv.keys[0]
	recv.mu.Unlock()
	if key != hash {
		t.Errorf("Idempotency-Key = %q, want %q", key, hash)
	}
	recv.none(t, 150*time.Millisecond)
	if n := recv.attempts(); n != 1 {
		t.Errorf("attempts = %d, want 1 (a stored row is sent once)", n)
	}
}

// A committed row wakes the worker; delivery does not wait for the poll.
func TestDurableWebhook_InsertWakesWorker(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	sink.tuning.poll = time.Hour
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)
	// Let the worker reach its idle wait before the row is written.
	time.Sleep(100 * time.Millisecond)

	writeAudit(t, a, "/woken")
	if p := recv.next(t); p["path"] != "/woken" {
		t.Errorf("accepted = %v, want /woken", p["path"])
	}
}

// A sink that was off for a while resumes from its saved position: the rows
// written meanwhile were never delivered, so they are sent, oldest first.
func TestDurableWebhook_ResumesAfterBeingDisabled(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	first := newDurableSink(url, store)
	stop := startDurable(t, first)
	writeAudit(t, New(store, WithWebhookSink(first)), "/enabled")
	recv.next(t)
	stop()

	writeAudit(t, New(store), "/while-off")

	second := newDurableSink(url, store)
	a := New(store, WithWebhookSink(second))
	startDurable(t, second)
	if p := recv.next(t); p["path"] != "/while-off" {
		t.Errorf("accepted = %v, want /while-off", p["path"])
	}
	writeAudit(t, a, "/enabled-again")
	if p := recv.next(t); p["path"] != "/enabled-again" {
		t.Errorf("accepted = %v, want /enabled-again", p["path"])
	}
}

// A refused delivery is retried until the receiver accepts it, and later
// events wait behind it so the order is kept.
func TestDurableWebhook_RetriesUntilAcceptedInOrder(t *testing.T) {
	recv, url := newWebhookReceiver(t, http.StatusServiceUnavailable, http.StatusBadGateway)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))

	writeAudit(t, a, "/first")
	writeAudit(t, a, "/second")
	startDurable(t, sink)

	if p := recv.next(t); p["path"] != "/first" {
		t.Errorf("first accepted = %v, want /first", p["path"])
	}
	if p := recv.next(t); p["path"] != "/second" {
		t.Errorf("second accepted = %v, want /second", p["path"])
	}
	if n := recv.attempts(); n != 4 {
		t.Errorf("attempts = %d, want 4 (two refused, two accepted)", n)
	}
	recv.mu.Lock()
	keys := append([]string(nil), recv.keys...)
	recv.mu.Unlock()
	if keys[0] == "" || keys[0] != keys[1] || keys[1] != keys[2] || keys[3] == keys[2] {
		t.Errorf("Idempotency-Key per attempt = %v, want the same key on each retry of /first and another for /second", keys)
	}
}

// Events recorded while no worker runs (an API restart, a receiver outage)
// are delivered by the next process, and delivered events are not sent again.
func TestDurableWebhook_ResumesAfterRestart(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)

	first := newDurableSink(url, store)
	a := New(store, WithWebhookSink(first))
	stop := startDurable(t, first)
	writeAudit(t, a, "/before")
	if p := recv.next(t); p["path"] != "/before" {
		t.Fatalf("accepted = %v, want /before", p["path"])
	}
	stop()

	// Nothing is running now; these rows must still get out later.
	writeAudit(t, a, "/down-1")
	writeAudit(t, a, "/down-2")

	second := newDurableSink(url, store)
	startDurable(t, second)
	if p := recv.next(t); p["path"] != "/down-1" {
		t.Errorf("accepted = %v, want /down-1", p["path"])
	}
	if p := recv.next(t); p["path"] != "/down-2" {
		t.Errorf("accepted = %v, want /down-2", p["path"])
	}
	recv.none(t, 100*time.Millisecond)
	if n := recv.attempts(); n != 3 {
		t.Errorf("attempts = %d, want 3 (no event sent twice)", n)
	}
}

// Turning the sink on does not replay rows stored before it was enabled.
func TestDurableWebhook_DoesNotReplayHistory(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	writeAudit(t, New(store), "/old-1")
	writeAudit(t, New(store), "/old-2")

	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)
	recv.none(t, 100*time.Millisecond)

	writeAudit(t, a, "/new")
	if p := recv.next(t); p["path"] != "/new" {
		t.Errorf("accepted = %v, want /new", p["path"])
	}
	recv.none(t, 100*time.Millisecond)
}

// While another replica holds an unexpired lease this one sends nothing; once
// the lease runs out it takes over from the saved position.
func TestDurableWebhook_HonoursAnotherReplicasLease(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	writeAudit(t, a, "/held")

	setLease := func(until time.Time) {
		t.Helper()
		cur := storedCursor(t, store)
		cur.Holder, cur.LeaseUntil = "other-replica", until.UTC().Format(time.RFC3339)
		raw, err := json.Marshal(cur)
		if err != nil {
			t.Fatalf("encode cursor: %v", err)
		}
		if _, err := store.DB.ExecContext(t.Context(),
			`UPDATE config SET value = ? WHERE key = ?`, string(raw), webhookCursorKey); err != nil {
			t.Fatalf("set lease: %v", err)
		}
	}

	setLease(time.Now().Add(time.Hour))
	startDurable(t, sink)
	recv.none(t, 150*time.Millisecond)

	setLease(time.Now().Add(-time.Minute))
	if p := recv.next(t); p["path"] != "/held" {
		t.Errorf("accepted = %v, want /held", p["path"])
	}
	if cur := storedCursor(t, store); cur.Holder != sink.holder {
		t.Errorf("holder = %q, want this sink (%q)", cur.Holder, sink.holder)
	}
}

// Stopping the worker releases the lease so the next process starts at once.
func TestDurableWebhook_ReleasesLeaseOnShutdown(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	stop := startDurable(t, sink)
	writeAudit(t, a, "/one")
	recv.next(t)
	stop()

	cur := storedCursor(t, store)
	if cur.Holder != "" || cur.LeaseUntil != "" {
		t.Errorf("cursor after shutdown = %+v, want no holder", cur)
	}
	var id int64
	if err := store.DB.QueryRowContext(t.Context(), `SELECT id FROM audit_events`).Scan(&id); err != nil {
		t.Fatalf("read row: %v", err)
	}
	if cur.LastID != id {
		t.Errorf("lastID = %d, want %d", cur.LastID, id)
	}
}

// Rows that retention deletes before the receiver took them are counted as
// dropped; rows already delivered are not.
func TestDurableWebhook_PruneCountsUndeliveredAsDropped(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))

	stop := startDurable(t, sink)
	writeAudit(t, a, "/delivered")
	recv.next(t)
	stop()
	writeAudit(t, a, "/lost-1")
	writeAudit(t, a, "/lost-2")

	before := counterValue(t, "dropped")
	deleted, err := a.Prune(t.Context(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if deleted != 3 {
		t.Errorf("deleted = %d, want 3", deleted)
	}
	if got := counterValue(t, "dropped") - before; got != 2 {
		t.Errorf("dropped delta = %v, want 2", got)
	}
}

// An event whose database write failed has no row to deliver from, so it
// still goes out once through the in-memory buffer, without id or hash.
func TestDurableWebhook_UnstoredEventUsesBuffer(t *testing.T) {
	recv, url := newWebhookReceiver(t)
	store := newStore(t)
	sink := newDurableSink(url, store)
	a := New(store, WithWebhookSink(sink))
	startDurable(t, sink)

	a.notifyWebhook(Event{TS: "2026-11-30T00:00:00Z", Actor: "root", Method: http.MethodPost, Path: "/unstored", Status: 500}, false)

	p := recv.next(t)
	if p["path"] != "/unstored" {
		t.Errorf("accepted = %v, want /unstored", p["path"])
	}
	if _, ok := p["id"]; ok {
		t.Errorf("payload has id for an event without a row: %v", p)
	}
	if _, ok := p["hash"]; ok {
		t.Errorf("payload has hash for an event without a row: %v", p)
	}
}
