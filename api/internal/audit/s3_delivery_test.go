package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// s3Object is one accepted upload.
type s3Object struct {
	key   string
	lines []map[string]any
}

// s3Receiver is a fake S3 endpoint that answers every upload with status and
// records the accepted ones. Its handler never blocks.
type s3Receiver struct {
	mu       sync.Mutex
	status   int
	attempts int
	objects  []s3Object
}

func newS3Receiver(t *testing.T, status int) (*s3Receiver, string) {
	t.Helper()
	r := &s3Receiver{status: status}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		obj := s3Object{key: strings.TrimPrefix(req.URL.Path, "/test-bucket/")}
		for line := range bytes.Lines(body) {
			var p map[string]any
			if err := json.Unmarshal(line, &p); err != nil {
				t.Errorf("decode line %q: %v", line, err)
			}
			obj.lines = append(obj.lines, p)
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		r.attempts++
		if r.status == http.StatusOK {
			r.objects = append(r.objects, obj)
			w.Header().Set("ETag", "test")
		}
		w.WriteHeader(r.status)
	}))
	t.Cleanup(srv.Close)
	return r, srv.URL
}

func (r *s3Receiver) answer(status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = status
}

func (r *s3Receiver) tried() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.attempts
}

func (r *s3Receiver) accepted() []s3Object {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.objects)
}

// paths returns the event path of every accepted line, in upload order.
func (r *s3Receiver) paths() []string {
	var out []string
	for _, obj := range r.accepted() {
		for _, line := range obj.lines {
			path, _ := line["path"].(string)
			out = append(out, path)
		}
	}
	return out
}

// newDurableS3 returns a durable sink with test-sized timings.
func newDurableS3(t *testing.T, url string, store *db.Store) *S3Sink {
	t.Helper()
	s, err := NewDurableS3Sink(S3Config{
		Endpoint: strings.TrimPrefix(url, "http://"), Bucket: "test-bucket", Prefix: "audit",
		Insecure: true, AccessKey: "test", SecretKey: "test",
	}, store)
	if err != nil {
		t.Fatalf("NewDurableS3Sink: %v", err)
	}
	s.tuning = s3Tuning{
		lease: 30 * time.Second, flushInterval: 20 * time.Millisecond,
		backoffMin: 5 * time.Millisecond, backoffMax: 20 * time.Millisecond,
	}
	return s
}

// startDurableS3 runs the worker until the returned function or the test's
// cleanup stops it and waits for it.
func startDurableS3(t *testing.T, s *S3Sink) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := startSink(ctx, s)
	stop = func() { cancel(); <-done }
	t.Cleanup(stop)
	return stop
}

func storedS3Cursor(t *testing.T, store *db.Store) deliveryCursor {
	t.Helper()
	cur, ok, err := s3Position.decode(store.ConfigValue(t.Context(), s3CursorKey))
	if err != nil || !ok {
		t.Fatalf("read S3 position: ok=%v err=%v", ok, err)
	}
	return cur
}

func setS3Cursor(t *testing.T, store *db.Store, cur deliveryCursor) {
	t.Helper()
	if _, err := store.DB.ExecContext(t.Context(),
		`UPDATE config SET value = ? WHERE key = ?`, cur.encode(), s3CursorKey); err != nil {
		t.Fatalf("set S3 position: %v", err)
	}
}

func newestRowID(t *testing.T, store *db.Store) int64 {
	t.Helper()
	var id int64
	if err := store.DB.QueryRowContext(t.Context(), `SELECT MAX(id) FROM audit_events`).Scan(&id); err != nil {
		t.Fatalf("read newest row: %v", err)
	}
	return id
}

// waitS3Position waits until the position has reached the newest row.
func waitS3Position(t *testing.T, store *db.Store) {
	t.Helper()
	newest := newestRowID(t, store)
	waitUntil(t, "the S3 position to reach the newest row", func() bool {
		return storedS3Cursor(t, store).LastID == newest
	})
}

func wantPaths(t *testing.T, recv *s3Receiver, want ...string) {
	t.Helper()
	if got := recv.paths(); !slices.Equal(got, want) {
		t.Errorf("uploaded paths = %v, want %v", got, want)
	}
}

// Rows from both write paths arrive in id order, each with its id and hash.
func TestDurableS3_UploadsRowsInOrder(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	sink := newDurableS3(t, url, store)
	a := New(store, WithS3Sink(sink))
	startDurableS3(t, sink)

	writeAudit(t, a, "/one")
	servePost(t, a, "/two")
	writeAudit(t, a, "/three")
	waitS3Position(t, store)

	wantPaths(t, recv, "/one", "/two", "/three")
	rows, err := pendingRows(t.Context(), store, 0, 10)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	i := 0
	for _, obj := range recv.accepted() {
		for _, line := range obj.lines {
			if row := rows[i]; row.hash == "" || line["id"] != float64(row.ID) || line["hash"] != row.hash {
				t.Errorf("line %d = %v, want id %d and hash %q", i, line, row.ID, row.hash)
			}
			i++
		}
	}
	if n := len(sink.ch); n != 0 {
		t.Errorf("buffered events = %d, want 0 (stored rows are not enqueued)", n)
	}
}

// While the endpoint fails, whether broken or refusing the credentials, the
// position stays and no row is skipped; all arrive once it accepts.
func TestDurableS3_KeepsRowsUntilAccepted(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			recv, url := newS3Receiver(t, status)
			store := newStore(t)
			sink := newDurableS3(t, url, store)
			a := New(store, WithS3Sink(sink))
			writeAudit(t, a, "/one")
			before := storedS3Cursor(t, store).LastID
			writeAudit(t, a, "/two")
			writeAudit(t, a, "/three")
			failed, sent := s3CounterValue(t, "failed"), s3CounterValue(t, "sent")
			startDurableS3(t, sink)

			waitUntil(t, "three attempts", func() bool { return recv.tried() >= 3 })
			if got := storedS3Cursor(t, store).LastID; got != before {
				t.Errorf("lastID while failing = %d, want %d", got, before)
			}
			// The third attempt may not be counted yet.
			if d := s3CounterValue(t, "failed") - failed; d < 6 {
				t.Errorf("failed delta = %v, want at least 6 (two attempts of three events)", d)
			}

			recv.answer(http.StatusOK)
			waitS3Position(t, store)
			wantPaths(t, recv, "/one", "/two", "/three")
			if d := s3CounterValue(t, "sent") - sent; d != 3 {
				t.Errorf("sent delta = %v, want 3", d)
			}
		})
	}
}

// Rows still waiting when the process ends are uploaded by the next one.
func TestDurableS3_ResumesAfterRestart(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusServiceUnavailable)
	store := newStore(t)
	first := newDurableS3(t, url, store)
	a := New(store, WithS3Sink(first))
	stop := startDurableS3(t, first)
	writeAudit(t, a, "/one")
	writeAudit(t, a, "/two")
	waitUntil(t, "a failed attempt", func() bool { return recv.tried() >= 1 })
	stop()
	if cur := storedS3Cursor(t, store); cur.Holder != "" || cur.LeaseUntil != "" {
		t.Errorf("position after shutdown = %+v, want no holder", cur)
	}

	recv.answer(http.StatusOK)
	startDurableS3(t, newDurableS3(t, url, store))
	waitS3Position(t, store)
	wantPaths(t, recv, "/one", "/two")
}

// Stopping the worker uploads the rows that were waiting for the interval.
func TestDurableS3_LastPassOnShutdown(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	sink := newDurableS3(t, url, store)
	sink.tuning.flushInterval = time.Hour
	a := New(store, WithS3Sink(sink))
	writeAudit(t, a, "/one")
	stop := startDurableS3(t, sink)
	waitS3Position(t, store)

	writeAudit(t, a, "/two")
	stop()
	wantPaths(t, recv, "/one", "/two")
	if cur := storedS3Cursor(t, store); cur.LastID != newestRowID(t, store) || cur.Holder != "" {
		t.Errorf("position after shutdown = %+v, want the newest row and no holder", cur)
	}
}

// Turning the sink on does not replay rows stored before it was enabled.
func TestDurableS3_DoesNotReplayHistory(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	writeAudit(t, New(store), "/old")

	sink := newDurableS3(t, url, store)
	a := New(store, WithS3Sink(sink))
	startDurableS3(t, sink)
	writeAudit(t, a, "/new")
	waitS3Position(t, store)
	wantPaths(t, recv, "/new")
}

// A full batch is uploaded at once; fewer rows wait for the interval.
func TestDurableS3_FullBatchDoesNotWait(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	sink := newDurableS3(t, url, store)
	sink.tuning.flushInterval = time.Hour
	a := New(store, WithS3Sink(sink))
	writeAudit(t, a, "/first")
	startDurableS3(t, sink)
	// The first pass is over once this row is out: from here on only a
	// signal can start another one.
	waitS3Position(t, store)

	for i := 1; i < s3FlushCountSize; i++ {
		writeAudit(t, a, fmt.Sprintf("/row-%d", i))
	}
	time.Sleep(50 * time.Millisecond)
	if n := recv.tried(); n != 1 {
		t.Errorf("uploads before the batch is full = %d, want 1", n)
	}
	writeAudit(t, a, "/last")
	waitS3Position(t, store)
	objects := recv.accepted()
	if len(objects) != 2 || len(objects[1].lines) != s3FlushCountSize {
		t.Fatalf("objects = %d, want 2 with %d lines in the second", len(objects), s3FlushCountSize)
	}
}

// A backlog goes out as several objects, in order, without waiting between them.
func TestDurableS3_DrainsBacklogInOrder(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	sink := newDurableS3(t, url, store)
	sink.tuning.flushInterval = time.Hour
	a := New(store, WithS3Sink(sink))
	want := make([]string, 0, 230)
	for i := range cap(want) {
		want = append(want, fmt.Sprintf("/row-%d", i))
		writeAudit(t, a, want[i])
	}
	startDurableS3(t, sink)
	waitS3Position(t, store)

	var sizes []int
	for _, obj := range recv.accepted() {
		sizes = append(sizes, len(obj.lines))
	}
	if !slices.Equal(sizes, []int{100, 100, 30}) {
		t.Errorf("object sizes = %v, want [100 100 30]", sizes)
	}
	wantPaths(t, recv, want...)
}

// Only the replica that holds the lease uploads; the other one takes over when
// the lease is released.
func TestDurableS3_SecondSinkWaitsForLease(t *testing.T) {
	recv1, url1 := newS3Receiver(t, http.StatusOK)
	recv2, url2 := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	first, second := newDurableS3(t, url1, store), newDurableS3(t, url2, store)
	a := New(store, WithS3Sink(first))
	stop := startDurableS3(t, first)
	writeAudit(t, a, "/one")
	waitS3Position(t, store)

	startDurableS3(t, second)
	writeAudit(t, a, "/two")
	waitS3Position(t, store)
	time.Sleep(60 * time.Millisecond)
	if n := recv2.tried(); n != 0 {
		t.Errorf("uploads by the second sink = %d, want 0 while the first holds the lease", n)
	}
	wantPaths(t, recv1, "/one", "/two")

	stop()
	writeAudit(t, a, "/three")
	waitS3Position(t, store)
	wantPaths(t, recv2, "/three")
}

// A replica that died without releasing its lease blocks delivery only until
// the lease runs out.
func TestDurableS3_TakesOverExpiredLease(t *testing.T) {
	recv, url := newS3Receiver(t, http.StatusOK)
	store := newStore(t)
	sink := newDurableS3(t, url, store)
	writeAudit(t, New(store, WithS3Sink(sink)), "/held")
	cur := storedS3Cursor(t, store)
	cur.Holder, cur.LeaseUntil = "other-replica", time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	setS3Cursor(t, store, cur)

	startDurableS3(t, sink)
	time.Sleep(100 * time.Millisecond)
	if n := recv.tried(); n != 0 {
		t.Errorf("uploads under another replica's lease = %d, want 0", n)
	}

	cur.LeaseUntil = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	setS3Cursor(t, store, cur)
	waitS3Position(t, store)
	wantPaths(t, recv, "/held")
	if got := storedS3Cursor(t, store).Holder; got != sink.holder {
		t.Errorf("holder = %q, want this sink (%q)", got, sink.holder)
	}
}
