package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/minio/minio-go/v7"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// Durable S3 delivery.
//
// Like the durable webhook (webhook_delivery.go), a sink with a store uses the
// audit table as its outbox and keeps a delivery position in the config table.
// One pass uploads a batch of rows past the position as one object, then moves
// the position. A failed upload is retried with backoff until S3 accepts it and
// later rows wait, so an outage, wrong credentials or a restart leaves no hole
// in the external trail. S3 judges no single line, so nothing is ever skipped.
//
// Delivery is at-least-once: a process that dies between an upload and the
// position update uploads those rows again. The object key is made from the
// batch, so the same batch overwrites its object; when more rows joined it
// meanwhile the rows are in two objects. Each line therefore carries the row id
// and hash for a consumer to drop repeats.

const (
	// s3CursorKey is the config-table key holding the delivery position.
	s3CursorKey = "audit.s3.cursor"

	// s3Lease is how long one API replica owns delivery after its last
	// renewal. It must exceed s3UploadTimeout plus the longest backoff so a
	// healthy owner never loses the lease between two attempts.
	s3Lease = 90 * time.Second

	s3BackoffMin = time.Second
	s3BackoffMax = 30 * time.Second

	// s3ShutdownBudget bounds the last pass after the worker is stopped.
	s3ShutdownBudget = 2 * time.Second
)

var s3Position = deliveryPosition{key: s3CursorKey, name: "S3"}

// s3Tuning holds the timings a durable sink runs with.
type s3Tuning struct {
	lease, flushInterval, backoffMin, backoffMax time.Duration
}

// NewDurableS3Sink returns a sink that uploads audit rows from store in order,
// with retry, from a saved position. Attach it with WithS3Sink and call Start
// to launch the delivery worker.
func NewDurableS3Sink(cfg S3Config, store *db.Store) (*S3Sink, error) {
	// The worker retries and renews its lease between attempts itself, so the
	// client makes one request per attempt.
	s, err := newS3Sink(cfg, 1)
	if err != nil {
		return nil, err
	}
	s.store = store
	s.holder = newDeliveryHolder()
	s.wake = make(chan struct{}, 1)
	s.tuning = s3Tuning{
		lease: s3Lease, flushInterval: s3FlushInterval,
		backoffMin: s3BackoffMin, backoffMax: s3BackoffMax,
	}
	return s, nil
}

// durable reports whether the sink delivers from the audit table.
func (s *S3Sink) durable() bool { return s != nil && s.store != nil }

// Wake tells the delivery worker that a new row was committed. It never
// blocks, and it signals the worker only once a full batch is waiting; fewer
// rows go out at the next flush interval.
func (s *S3Sink) Wake() {
	if s.waiting.Add(1) < s3FlushCountSize {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *S3Sink) lease() deliveryLease {
	return deliveryLease{deliveryPosition: s3Position, store: s.store, holder: s.holder, ttl: s.tuning.lease}
}

// runDurable is Start for a durable sink.
func (s *S3Sink) runDurable(ctx context.Context) {
	for ctx.Err() == nil {
		// Reset before reading: a row counted from here on may be missing
		// from this pass, one counted before cannot be.
		s.waiting.Store(0)
		more, err := s.uploadPending(ctx, false)
		if err != nil && ctx.Err() == nil {
			// Driver errors can contain credentials or SQL values.
			slog.Warn("audit s3 delivery pass failed")
		}
		if ctx.Err() == nil && s.sendUnstored(ctx) {
			more = true
		}
		if more {
			continue
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-time.After(s.tuning.flushInterval):
		}
	}
	s.finish(ctx)
}

// finish makes one last bounded pass after the worker was stopped, then gives
// up the lease. Rows it does not upload go out after the next start.
func (s *S3Sink) finish(ctx context.Context) {
	lastCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3ShutdownBudget)
	defer cancel()
	for {
		more, err := s.uploadPending(lastCtx, true)
		if err != nil {
			slog.Warn("audit s3 delivery pass failed")
		}
		if !more {
			break
		}
	}
	s.lease().release(ctx)
	s.drain(ctx, nil)
}

// sendUnstored ships buffered events that have no row to deliver from, once
// and best effort. It reports whether more may be waiting.
func (s *S3Sink) sendUnstored(ctx context.Context) bool {
	var events []Event
	for len(events) < s3FlushCountSize {
		select {
		case e := <-s.ch:
			events = append(events, e)
			continue
		default:
		}
		break
	}
	s.pushBatch(ctx, events)
	return len(events) == s3FlushCountSize
}

// uploadPending uploads one batch of rows past the saved position, under the
// delivery lease, and moves the position. A failed upload is retried for as
// long as this replica holds the lease, or not at all with once. It reports
// whether the batch was full, so more rows may be waiting.
func (s *S3Sink) uploadPending(ctx context.Context, once bool) (bool, error) {
	held, ok, err := s.lease().begin(ctx)
	if err != nil || !ok {
		return false, err
	}
	rows, err := pendingRows(ctx, s.store, held.cur.LastID, s3FlushCountSize)
	if err != nil || len(rows) == 0 {
		return false, err
	}
	rows, body := encodeRows(rows)
	// Take or renew the lease only when there is something to upload, so an
	// idle sink does not write to the database on every interval.
	if err = held.save(ctx, held.cur.LastID); err == nil {
		err = s.uploadRows(ctx, held, rows, body, once)
	}
	if errors.Is(err, errLeaseLost) {
		return false, nil
	}
	full := len(rows) == s3FlushCountSize || len(body) >= s3FlushByteSize
	return full && held.moved, err
}

// uploadRows uploads one batch and moves the position past it.
func (s *S3Sink) uploadRows(ctx context.Context, held *heldPosition, rows []storedRow, body []byte, once bool) error {
	key := s.rowsKey(rows)
	backoff := s.tuning.backoffMin
	for !s.tryUpload(ctx, key, body, len(rows)) {
		if once {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, s.tuning.backoffMax)
		// Renew before every retry; stop when another replica took over.
		if err := held.save(ctx, held.cur.LastID); err != nil {
			return err
		}
	}
	return held.save(ctx, rows[len(rows)-1].ID)
}

// tryUpload makes one upload attempt, counts it and reports whether S3
// accepted the object.
func (s *S3Sink) tryUpload(ctx context.Context, key string, body []byte, events int) bool {
	err := s.putObject(ctx, key, body)
	if err == nil {
		s3Events.WithLabelValues("sent").Add(float64(events))
		return true
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return false // stopped by shutdown: the last pass repeats the batch
	}
	s3Events.WithLabelValues("failed").Add(float64(events))
	attrs := []any{"err", err, "endpoint", s.endpoint, "bucket", s.bucket, "key", key, "events", events}
	if status := minio.ToErrorResponse(err).StatusCode; status != 0 {
		attrs = append(attrs, "status", status)
	}
	slog.Warn("audit s3 upload failed; keeping the events until it succeeds", attrs...)
	return false
}

// encodeRows encodes rows as NDJSON and returns the rows it took: it stops
// after the row that brings the body to s3FlushByteSize.
func encodeRows(rows []storedRow) ([]storedRow, []byte) {
	var buf bytes.Buffer
	for i, row := range rows {
		fields := eventFields(row.Event)
		fields["id"] = row.ID
		if row.hash != "" {
			fields["hash"] = row.hash
		}
		_ = json.NewEncoder(&buf).Encode(fields)
		if buf.Len() >= s3FlushByteSize {
			return rows[:i+1], buf.Bytes()
		}
	}
	return rows, buf.Bytes()
}

// rowsKey returns the object key of a batch:
// <prefix>/<YYYY>/<MM>/<DD>/<HHMMSS>-<firstID>-<lastID>-<count>.ndjson
// with the first row's time, so uploading the same batch again overwrites it.
// Rows are only ever removed from an id range (retention), never added, so the
// count tells a batch from a smaller one with the same first and last row.
func (s *S3Sink) rowsKey(rows []storedRow) string {
	at, err := time.Parse(time.RFC3339, rows[0].TS)
	if err != nil {
		at = time.Now()
	}
	return s.withPrefix(fmt.Sprintf("%s-%d-%d-%d.ndjson",
		at.UTC().Format("2006/01/02/150405"), rows[0].ID, rows[len(rows)-1].ID, len(rows)))
}
