package audit

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The key is built from the batch alone, in UTC, with or without a prefix.
func TestDurableS3_RowsKey(t *testing.T) {
	batch := []storedRow{
		{Event: Event{ID: 7, TS: "2026-06-30T01:02:03+02:00"}},
		{Event: Event{ID: 8, TS: "2026-07-01T09:00:00Z"}},
		{Event: Event{ID: 12, TS: "2026-07-01T09:00:01Z"}},
	}
	sink := newDurableS3(t, "http://127.0.0.1:1", newStore(t))
	if got, want := sink.rowsKey(batch), "audit/2026/06/29/230203-7-12-3.ndjson"; got != want {
		t.Errorf("key = %q, want %q", got, want)
	}
	sink.prefix = ""
	if got, want := sink.rowsKey(batch), "2026/06/29/230203-7-12-3.ndjson"; got != want {
		t.Errorf("key without prefix = %q, want %q", got, want)
	}
	batch[0].TS = "not a time"
	if got := sink.rowsKey(batch); !regexp.MustCompile(`^\d{4}/\d{2}/\d{2}/\d{6}-7-12-3\.ndjson$`).MatchString(got) {
		t.Errorf("key with an unreadable time = %q", got)
	}
}

// A process that dies after the upload and before the position is saved
// uploads the same batch to the same key.
func TestDurableS3_RepeatedBatchOverwritesObject(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	sink := newDurableS3(t, url, store)
	a := New(store, WithS3Sink(sink))
	writeAudit(t, a, "/one")
	before := storedS3Cursor(t, store)
	writeAudit(t, a, "/two")
	stop := startDurableS3(t, sink)
	waitS3Position(t, store)
	stop()

	setS3Cursor(t, store, before)
	startDurableS3(t, newDurableS3(t, url, store))
	waitS3Position(t, store)
	objects := recv.accepted()
	if len(objects) != 2 || objects[0].key != objects[1].key {
		t.Errorf("objects = %+v, want the same key twice", objects)
	}
}

// A batch ends with the row that brings it to the byte limit, and a row
// without a hash has no hash field.
func TestDurableS3_EncodeRowsStopsAtByteLimit(t *testing.T) {
	big := strings.Repeat("x", s3FlushByteSize/2)
	rows := []storedRow{
		{Event: Event{ID: 1, Path: big}}, {Event: Event{ID: 2, Path: big}}, {Event: Event{ID: 3, Path: "/later"}},
	}
	took, body := encodeRows(rows)
	if len(took) != 2 || len(body) < s3FlushByteSize {
		t.Errorf("took %d rows, %d bytes; want 2 rows and at least %d bytes", len(took), len(body), s3FlushByteSize)
	}
	took, body = encodeRows(rows[2:])
	if len(took) != 1 || !strings.Contains(string(body), `"id":3`) || strings.Contains(string(body), `"hash"`) {
		t.Errorf("small batch = %d rows, %s", len(took), body)
	}
}

// An event whose database write failed is uploaded from the buffer, without
// id or hash.
func TestDurableS3_UploadsEventWithoutRow(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	sink := newDurableS3(t, url, newStore(t))
	startDurableS3(t, sink)

	sink.Enqueue(unstoredEvent())
	waitUntil(t, "the upload", func() bool { return len(recv.accepted()) == 1 })
	line := recv.accepted()[0].lines[0]
	_, hasID := line["id"]
	_, hasHash := line["hash"]
	if line["path"] != "/unstored" || hasID || hasHash {
		t.Errorf("line = %v, want /unstored without id and hash", line)
	}
}

// An event without a row that S3 refuses for good is lost: it counts as
// "dropped", not as a "failed" attempt that is repeated.
func TestDurableS3_RefusedEventWithoutRowCountsDropped(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusForbidden)
	sink := newDurableS3(t, url, newStore(t))
	dropped, failed := s3CounterValue(t, "dropped"), s3CounterValue(t, "failed")
	stop := startDurableS3(t, sink)

	sink.Enqueue(unstoredEvent())
	waitUntil(t, "the refused upload", func() bool { return recv.tried() >= 1 })
	stop()
	if d := s3CounterValue(t, "dropped") - dropped; d != 1 {
		t.Errorf("dropped delta = %v, want 1", d)
	}
	if d := s3CounterValue(t, "failed") - failed; d != 0 {
		t.Errorf("failed delta = %v, want 0", d)
	}
}

// A deferred write reaches the S3 sink once, when the row is finally stored.
func TestS3Sink_DeferredWriteNotifiesOnce(t *testing.T) {
	_, _, _, plain := newSinkAuditor(t)
	store := newStore(t)
	for name, tc := range map[string]struct {
		sink     *S3Sink
		notified func(*S3Sink) int
	}{
		"in memory": {plain, func(s *S3Sink) int { return len(s.ch) }},
		"durable": {newDurableS3(t, "http://127.0.0.1:1", store), func(s *S3Sink) int {
			return int(s.waiting.Load()) + len(s.ch)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			a := New(store, WithS3Sink(tc.sink))
			release := holdChain(t, a)
			servePost(t, a, "/late")
			if n := tc.notified(tc.sink); n != 0 {
				t.Errorf("notifications before the row is stored = %d, want 0", n)
			}
			release()
			if !waitLate(t, a, 5*time.Second) {
				t.Fatal("deferred event was not written")
			}
			if n := tc.notified(tc.sink); n != 1 {
				t.Errorf("notifications = %d, want 1", n)
			}
		})
	}
}

// Retention removes rows S3 has not taken and counts them as dropped, or keeps
// them and counts them as retained when asked.
func TestDurableS3_PruneUndelivered(t *testing.T) {
	for name, tc := range map[string]struct {
		keep                      bool
		deleted                   int64
		wantDropped, wantRetained float64
	}{
		"dropped":  {false, 3, 2, 0},
		"retained": {true, 1, 0, 2},
	} {
		t.Run(name, func(t *testing.T) {
			_, url := newS3Receiver(t, http.StatusOK)
			store := newStore(t)
			sink := newDurableS3(t, url, store)
			a := New(store, WithS3Sink(sink), WithRetentionKeepUndelivered(tc.keep))
			stop := startDurableS3(t, sink)
			writeAudit(t, a, "/delivered")
			waitS3Position(t, store)
			stop()
			writeAudit(t, a, "/waiting-1")
			writeAudit(t, a, "/waiting-2")

			dropped, retained := s3CounterValue(t, "dropped"), s3CounterValue(t, "retained")
			deleted, err := a.Prune(t.Context(), time.Now().Add(time.Hour))
			if err != nil || deleted != tc.deleted {
				t.Fatalf("Prune = %d, %v; want %d", deleted, err, tc.deleted)
			}
			if d := s3CounterValue(t, "dropped") - dropped; d != tc.wantDropped {
				t.Errorf("dropped delta = %v, want %v", d, tc.wantDropped)
			}
			if d := s3CounterValue(t, "retained") - retained; d != tc.wantRetained {
				t.Errorf("retained delta = %v, want %v", d, tc.wantRetained)
			}
		})
	}
}

// With both durable sinks, retention keeps what the slower one still needs.
func TestPruneKeepsRowsForSlowerSink(t *testing.T) {
	_, s3URL := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	s3 := newDurableS3(t, s3URL, store)
	hook := newDurableSink("http://127.0.0.1:1", store) // never started
	a := New(store, WithWebhookSink(hook), WithS3Sink(s3), WithRetentionKeepUndelivered(true))
	startDurableS3(t, s3)
	writeAudit(t, a, "/one")
	writeAudit(t, a, "/two")
	waitS3Position(t, store)

	hookRetained, s3Retained := counterValue(t, "retained"), s3CounterValue(t, "retained")
	deleted, err := a.Prune(t.Context(), time.Now().Add(time.Hour))
	if err != nil || deleted != 0 {
		t.Fatalf("Prune = %d, %v; want nothing deleted", deleted, err)
	}
	if d := counterValue(t, "retained") - hookRetained; d != 2 {
		t.Errorf("webhook retained delta = %v, want 2", d)
	}
	if d := s3CounterValue(t, "retained") - s3Retained; d != 0 {
		t.Errorf("S3 retained delta = %v, want 0", d)
	}
}
