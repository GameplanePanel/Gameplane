package audit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// Durable webhook delivery.
//
// The audit table is the outbox: every event is already a committed row with
// a sequential id. A durable sink keeps a delivery position (the id of the
// last row the endpoint accepted or refused) in the config table and ships
// rows past it in id order. A failed delivery is retried with backoff until it
// succeeds, so an outage, a full buffer or a restart no longer leaves a hole
// in the external trail. The one exception is a row the endpoint answers with
// 400 or 413: it can never be accepted, so it is logged, counted as "rejected"
// and skipped instead of holding every later row. Delivery is at-least-once: a
// row can be sent twice when the process dies between the endpoint's 2xx and
// the position update, so each payload carries the row id and hash for the
// receiver to drop repeats.

const (
	// webhookCursorKey is the config-table key holding the delivery position.
	webhookCursorKey = "audit.webhook.cursor"

	// webhookLease is how long one API replica owns delivery after its last
	// renewal. It must exceed the client timeout plus the longest backoff so
	// a healthy owner never loses the lease between two attempts.
	webhookLease = 90 * time.Second

	webhookBatch      = 100
	webhookPoll       = 5 * time.Second
	webhookBackoffMin = time.Second
	webhookBackoffMax = 30 * time.Second
)

// webhookCursor is the JSON value stored under webhookCursorKey. LastID is
// the newest delivered or refused row. Holder and LeaseUntil name the replica
// that currently delivers, so several API replicas do not all send every event.
type webhookCursor struct {
	LastID     int64  `json:"lastID"`
	Holder     string `json:"holder,omitempty"`
	LeaseUntil string `json:"leaseUntil,omitempty"`
}

// encode returns the stored JSON form. It cannot fail: the cursor holds only
// an integer and strings.
func (c webhookCursor) encode() string {
	raw, _ := json.Marshal(c)
	return string(raw)
}

// webhookTuning holds the timings a durable sink runs with.
type webhookTuning struct {
	lease, poll, backoffMin, backoffMax time.Duration
}

// NewDurableWebhookSink returns a sink that delivers audit rows from store in
// order, with retry, from a saved position. Attach it with WithWebhookSink and
// call Start to launch the delivery worker.
func NewDurableWebhookSink(url, authHeader string, store *db.Store) *WebhookSink {
	s := NewWebhookSink(url, authHeader)
	s.store = store
	s.holder = newWebhookHolder()
	s.wake = make(chan struct{}, 1)
	s.tuning = webhookTuning{
		lease: webhookLease, poll: webhookPoll,
		backoffMin: webhookBackoffMin, backoffMax: webhookBackoffMax,
	}
	return s
}

// newWebhookHolder names this replica in the delivery lease. crypto/rand
// cannot fail since Go 1.24, so there is no fallback.
func newWebhookHolder() string { return rand.Text() }

// durable reports whether the sink delivers from the audit table.
func (s *WebhookSink) durable() bool { return s != nil && s.store != nil }

// Wake tells the delivery worker that a new row was committed. It never
// blocks; the worker also polls, so a lost signal only delays delivery.
func (s *WebhookSink) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// ensureWebhookCursorTx creates the delivery position, inside the transaction
// that appends row newID, when none exists yet. Delivery then starts with
// that row: turning the sink on must not replay the whole stored history.
func ensureWebhookCursorTx(ctx context.Context, tx *sql.Tx, newID int64) error {
	_, ok, err := db.ConfigValueTx(ctx, tx, webhookCursorKey)
	if err != nil {
		return fmt.Errorf("read audit webhook position: %w", err)
	}
	if ok {
		return nil
	}
	if err := writeConfigTx(ctx, tx, webhookCursorKey, webhookCursor{LastID: newID - 1}.encode()); err != nil {
		return fmt.Errorf("write audit webhook position: %w", err)
	}
	return nil
}

// webhookDeliveredID returns the id of the last row the webhook delivered or
// the receiver refused, or math.MaxInt64 when no delivery position exists
// (nothing is waiting).
func webhookDeliveredID(ctx context.Context, tx *sql.Tx) (int64, error) {
	raw, ok, err := db.ConfigValueTx(ctx, tx, webhookCursorKey)
	if err != nil {
		return 0, fmt.Errorf("read audit webhook position: %w", err)
	}
	if !ok {
		return math.MaxInt64, nil
	}
	var cur webhookCursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return 0, fmt.Errorf("decode audit webhook position: %w", err)
	}
	return cur.LastID, nil
}

// countUndeliveredBefore returns how many rows a retention sweep with this
// cutoff removes before the webhook delivered them.
func countUndeliveredBefore(ctx context.Context, tx *sql.Tx, cutoffStr string) (int64, error) {
	raw, ok, err := db.ConfigValueTx(ctx, tx, webhookCursorKey)
	if err != nil || !ok {
		return 0, err
	}
	var cur webhookCursor
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return 0, fmt.Errorf("decode audit webhook position: %w", err)
	}
	var n int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE ts < ? AND id > ?`, cutoffStr, cur.LastID,
	).Scan(&n); err != nil {
		return 0, fmt.Errorf("count undelivered audit events: %w", err)
	}
	return n, nil
}

// runDurable is Start for a durable sink.
func (s *WebhookSink) runDurable(ctx context.Context) {
	for {
		delivered, err := s.deliverPending(ctx)
		if err != nil && ctx.Err() == nil {
			// Driver errors can contain credentials or SQL values.
			slog.Warn("audit webhook delivery pass failed")
		}
		if ctx.Err() != nil {
			s.releaseLease(ctx)
			return
		}
		if delivered && err == nil {
			continue // more rows may be waiting
		}
		select {
		case <-ctx.Done():
			s.releaseLease(ctx)
			return
		case e := <-s.ch:
			s.post(ctx, e)
		case <-s.wake:
		case <-time.After(s.tuning.poll):
		}
	}
}

// deliverPending ships one batch of rows past the saved position, under the
// delivery lease. It reports whether it delivered or skipped at least one row.
// A row that keeps failing is retried for as long as this replica holds the
// lease, and later rows wait behind it. Only a row the endpoint refuses for
// good (deliveryRejected) is skipped; the position moves past it as if sent.
func (s *WebhookSink) deliverPending(ctx context.Context) (bool, error) {
	raw, cur, ok, err := s.loadCursor(ctx)
	if err != nil || !ok {
		return false, err
	}
	if cur.Holder != "" && cur.Holder != s.holder {
		if until, perr := time.Parse(time.RFC3339, cur.LeaseUntil); perr == nil && until.After(time.Now().UTC()) {
			return false, nil // another replica delivers
		}
	}
	events, err := s.pendingEvents(ctx, cur.LastID)
	if err != nil || len(events) == 0 {
		return false, err
	}
	// Take or renew the lease only when there is something to send, so an
	// idle sink does not write to the database on every poll.
	if raw, ok, err = s.saveCursor(ctx, raw, cur.LastID); err != nil || !ok {
		return false, err
	}
	delivered := false
	for _, e := range events {
		if err := ctx.Err(); err != nil {
			return delivered, err
		}
		backoff := s.tuning.backoffMin
		for s.deliver(ctx, e.Event, e.hash) == deliveryRetry {
			select {
			case <-ctx.Done():
				return delivered, ctx.Err()
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, s.tuning.backoffMax)
			// Renew before every retry; stop when another replica took over.
			if raw, ok, err = s.saveCursor(ctx, raw, cur.LastID); err != nil || !ok {
				return delivered, err
			}
		}
		cur.LastID = e.ID
		delivered = true
		if raw, ok, err = s.saveCursor(ctx, raw, cur.LastID); err != nil || !ok {
			return delivered, err
		}
	}
	return delivered, nil
}

func (s *WebhookSink) loadCursor(ctx context.Context) (string, webhookCursor, bool, error) {
	var cur webhookCursor
	raw, ok, err := s.store.ConfigValue(ctx, webhookCursorKey)
	if err != nil {
		return "", cur, false, fmt.Errorf("read audit webhook position: %w", err)
	}
	if !ok {
		return "", cur, false, nil // nothing appended since the sink was enabled
	}
	if err := json.Unmarshal([]byte(raw), &cur); err != nil {
		return "", cur, false, fmt.Errorf("decode audit webhook position: %w", err)
	}
	return raw, cur, true, nil
}

// saveCursor writes the position with a renewed lease, only when the stored
// value is still prev. ok=false means another replica changed it meanwhile.
func (s *WebhookSink) saveCursor(ctx context.Context, prev string, lastID int64) (string, bool, error) {
	return s.writeCursor(ctx, prev, webhookCursor{
		LastID: lastID, Holder: s.holder,
		LeaseUntil: time.Now().UTC().Add(s.tuning.lease).Format(time.RFC3339),
	})
}

func (s *WebhookSink) writeCursor(ctx context.Context, prev string, next webhookCursor) (string, bool, error) {
	raw := next.encode()
	// The position must survive a cancelled worker context: a delivered row
	// whose position is not saved is sent again after restart.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var n int64
	res, err := s.store.DB.ExecContext(writeCtx,
		`UPDATE config SET value = ?, updated_at = ? WHERE key = ? AND value = ?`,
		raw, db.NowTimestamp(), webhookCursorKey, prev)
	if err == nil {
		n, err = res.RowsAffected()
	}
	if err != nil {
		return "", false, fmt.Errorf("write audit webhook position: %w", err)
	}
	return raw, n == 1, nil
}

// releaseLease gives up delivery on shutdown so the next process does not
// wait for the lease to run out.
func (s *WebhookSink) releaseLease(parent context.Context) {
	// The worker's context is already cancelled here; keep its values only.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	raw, cur, ok, err := s.loadCursor(ctx)
	if err != nil || !ok || cur.Holder != s.holder {
		return
	}
	_, _, _ = s.writeCursor(ctx, raw, webhookCursor{LastID: cur.LastID})
}

// webhookRow is a stored audit row with the chain hash that identifies it.
type webhookRow struct {
	Event
	hash string
}

func (s *WebhookSink) pendingEvents(ctx context.Context, after int64) ([]webhookRow, error) {
	rows, err := s.store.DB.QueryContext(ctx,
		`SELECT id, ts, actor, method, path, target, status, ip, reason, source, hash
		   FROM audit_events WHERE id > ? ORDER BY id LIMIT ?`, after, webhookBatch)
	if err != nil {
		return nil, fmt.Errorf("read undelivered audit events: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []webhookRow
	for rows.Next() {
		var e webhookRow
		var target, ip, reason, source, hash sql.NullString
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &target, &e.Status, &ip, &reason, &source, &hash); err != nil {
			return nil, fmt.Errorf("scan undelivered audit event: %w", err)
		}
		e.Target, e.IP, e.Reason, e.Source, e.hash = target.String, ip.String, reason.String, source.String, hash.String
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read undelivered audit events: %w", err)
	}
	return out, nil
}
