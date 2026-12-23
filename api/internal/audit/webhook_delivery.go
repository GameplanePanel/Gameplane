package audit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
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
// 400 or 413 while it accepts a later one: that row can never be accepted, so
// it is logged, counted as "rejected" and skipped instead of holding every
// later row. An endpoint that answers 400 or 413 to everything is
// misconfigured, not picky: nothing is skipped and delivery waits for it like
// for any other outage. Delivery is at-least-once: a row can be sent twice,
// for example when the process dies between the endpoint's 2xx and the position
// update, so each payload carries the row id and hash for the receiver to drop
// repeats.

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

	// webhookRefusedMax is how many refused rows one pass tries in a row
	// before it takes the endpoint for misconfigured.
	webhookRefusedMax = 10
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
	var refusedWait time.Duration
	for {
		s.sendUnstored(ctx)
		delivered, err := s.deliverPending(ctx)
		if err != nil && ctx.Err() == nil {
			// Driver errors can contain credentials or SQL values.
			slog.Warn("audit webhook delivery pass failed")
		}
		if ctx.Err() != nil {
			s.releaseLease(ctx)
			return
		}
		if s.refusing {
			// New rows do not cut this wait short: each pass repeats every
			// refused row.
			refusedWait = min(max(refusedWait*2, s.tuning.backoffMin), s.tuning.backoffMax)
			select {
			case <-ctx.Done():
			case <-time.After(refusedWait):
			}
			continue
		}
		refusedWait = 0
		if delivered && err == nil {
			continue // more rows may be waiting
		}
		// An unstored event that failed waits for the next poll; later ones
		// stay buffered behind it.
		unstored := s.ch
		if s.unstored != nil {
			unstored = nil
		}
		select {
		case <-ctx.Done():
			s.releaseLease(ctx)
			return
		case e := <-unstored:
			s.unstored = &e
		case <-s.wake:
		case <-time.After(s.tuning.poll):
		}
	}
}

// sendUnstored ships the events that have no row to deliver from, oldest
// first. The first one that fails is kept for the next pass: this process
// holds the only copy, so it is retried for as long as the process lives.
func (s *WebhookSink) sendUnstored(ctx context.Context) {
	for ctx.Err() == nil {
		if s.unstored == nil {
			select {
			case e := <-s.ch:
				s.unstored = &e
			default:
				return
			}
		}
		if s.post(ctx, *s.unstored) == deliveryRetry {
			return
		}
		s.unstored = nil
	}
}

// deliveryPass is one run over the waiting rows under the delivery lease.
type deliveryPass struct {
	sink *WebhookSink
	raw  string // stored cursor value, for the compare-and-swap
	cur  webhookCursor
	// refused holds the rows answered 400 or 413 since the last accepted one.
	// The saved position stays before them until they are settled.
	refused []webhookRow
	// recheck means the endpoint may have changed since it refused those
	// rows, so they are sent again before any of them is skipped.
	recheck bool
	moved   bool // the position moved
}

// errLeaseLost ends a pass quietly: another replica changed the position.
var errLeaseLost = errors.New("audit webhook delivery taken over")

// deliverPending ships one batch of rows past the saved position, under the
// delivery lease. It reports whether the position moved.
//
// A row that keeps failing is retried for as long as this replica holds the
// lease, and later rows wait behind it. A row the endpoint refuses
// (deliveryRejected) is skipped only once the endpoint accepts a later row,
// which proves that the refusal is about that row. When nothing is accepted,
// s.refusing is set and the position stays before the refused rows.
func (s *WebhookSink) deliverPending(ctx context.Context) (bool, error) {
	raw, cur, ok, err := s.loadCursor(ctx)
	if err != nil || !ok {
		return false, err
	}
	if cur.Holder != "" && cur.Holder != s.holder {
		if until, perr := time.Parse(time.RFC3339, cur.LeaseUntil); perr == nil && until.After(time.Now().UTC()) {
			s.refusing = false
			return false, nil // another replica delivers
		}
	}
	events, err := s.pendingEvents(ctx, cur.LastID)
	if err != nil {
		return false, err
	}
	if len(events) == 0 {
		s.refusing = false
		return false, nil
	}
	p := &deliveryPass{sink: s, raw: raw, cur: cur, recheck: s.refusing}
	// Take or renew the lease only when there is something to send, so an
	// idle sink does not write to the database on every poll.
	if err = p.save(ctx, cur.LastID); err == nil {
		err = p.run(ctx, events)
	}
	s.refusing = len(p.refused) > 0
	if errors.Is(err, errLeaseLost) {
		err = nil
	}
	return p.moved, err
}

func (p *deliveryPass) run(ctx context.Context, events []webhookRow) error {
	for _, e := range events {
		if err := ctx.Err(); err != nil {
			return err
		}
		result, err := p.send(ctx, e)
		if err != nil {
			return err
		}
		if result == deliverySent {
			if err := p.settle(ctx); err != nil {
				return err
			}
			if err := p.save(ctx, e.ID); err != nil {
				return err
			}
			continue
		}
		p.refused = append(p.refused, e)
		if len(p.refused) == webhookRefusedMax {
			break
		}
	}
	if len(p.refused) == 0 {
		return nil
	}
	// Look past a long run of refused rows once, at the newest row, so such a
	// run cannot stop delivery for good. An accepted newest row is sent again
	// when its turn comes.
	if len(p.refused) == webhookRefusedMax {
		newest, err := p.sink.newestEvent(ctx)
		if err != nil {
			return err
		}
		if newest.ID > p.refused[len(p.refused)-1].ID {
			result, err := p.send(ctx, newest)
			if err != nil {
				return err
			}
			if result == deliverySent {
				return p.settle(ctx)
			}
		}
	}
	webhookEvents.WithLabelValues("failed").Add(float64(len(p.refused)))
	slog.Error("audit webhook refuses every event; keeping them until it accepts one",
		"firstID", p.refused[0].ID, "tried", len(p.refused))
	return nil
}

// send delivers one row, retrying with backoff until the endpoint accepts or
// refuses it.
func (p *deliveryPass) send(ctx context.Context, e webhookRow) (deliveryResult, error) {
	s := p.sink
	if e.hash != "" && e.hash == s.lastSent {
		return deliverySent, nil // accepted before, but its position was not saved
	}
	backoff := s.tuning.backoffMin
	for {
		result := s.deliver(ctx, e.Event, e.hash)
		if result != deliveryRetry {
			if result == deliverySent {
				s.lastSent = e.hash
			}
			return result, nil
		}
		p.recheck = true
		select {
		case <-ctx.Done():
			return deliveryRetry, ctx.Err()
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, s.tuning.backoffMax)
		// Renew before every retry; stop when another replica took over.
		if err := p.save(ctx, p.cur.LastID); err != nil {
			return deliveryRetry, err
		}
	}
}

// settle moves the position past the refused rows, after the endpoint has
// accepted a later one. A single refusal right before that acceptance is
// final. Otherwise the endpoint may have been repaired in between, so each row
// gets one more attempt first.
func (p *deliveryPass) settle(ctx context.Context) error {
	recheck := p.recheck || len(p.refused) > 1
	accepted := p.sink.lastSent
	for len(p.refused) > 0 {
		e := p.refused[0]
		result := deliveryRejected
		if recheck {
			var err error
			if result, err = p.send(ctx, e); err != nil {
				return err
			}
		}
		if result == deliveryRejected {
			webhookEvents.WithLabelValues("rejected").Inc()
			slog.Error("audit webhook refused event but accepts others; skipping it", "id", e.ID)
		}
		if err := p.save(ctx, e.ID); err != nil {
			return err
		}
		p.refused = p.refused[1:]
	}
	p.sink.lastSent = accepted
	p.recheck = false
	return nil
}

// save stores the position and renews the lease.
func (p *deliveryPass) save(ctx context.Context, lastID int64) error {
	raw, ok, err := p.sink.saveCursor(ctx, p.raw, lastID)
	if err != nil {
		return err
	}
	if !ok {
		return errLeaseLost
	}
	p.moved = p.moved || lastID != p.cur.LastID
	p.raw, p.cur.LastID = raw, lastID
	return nil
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

const webhookRowColumns = `id, ts, actor, method, path, target, status, ip, reason, source, hash`

// pendingEvents returns the next batch of rows past the position, in id order.
func (s *WebhookSink) pendingEvents(ctx context.Context, after int64) ([]webhookRow, error) {
	return s.readEvents(ctx,
		`SELECT `+webhookRowColumns+` FROM audit_events WHERE id > ? ORDER BY id LIMIT ?`, after, webhookBatch)
}

// newestEvent returns the newest stored row, or a zero row when there is none.
func (s *WebhookSink) newestEvent(ctx context.Context) (webhookRow, error) {
	rows, err := s.readEvents(ctx,
		`SELECT `+webhookRowColumns+` FROM audit_events ORDER BY id DESC LIMIT 1`)
	if err != nil || len(rows) == 0 {
		return webhookRow{}, err
	}
	return rows[0], nil
}

func (s *WebhookSink) readEvents(ctx context.Context, query string, args ...any) ([]webhookRow, error) {
	rows, err := s.store.DB.QueryContext(ctx, query, args...)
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
