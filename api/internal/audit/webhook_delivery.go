package audit

import (
	"context"
	"errors"
	"log/slog"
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
// the newest delivered or refused row.
type webhookCursor = deliveryCursor

var webhookPosition = deliveryPosition{key: webhookCursorKey, name: "webhook"}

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
	s.holder = newDeliveryHolder()
	s.wake = make(chan struct{}, 1)
	s.tuning = webhookTuning{
		lease: webhookLease, poll: webhookPoll,
		backoffMin: webhookBackoffMin, backoffMax: webhookBackoffMax,
	}
	return s
}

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

func (s *WebhookSink) lease() deliveryLease {
	return deliveryLease{deliveryPosition: webhookPosition, store: s.store, holder: s.holder, ttl: s.tuning.lease}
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
			s.lease().release(ctx)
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
			s.lease().release(ctx)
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
	for ctx.Err() == nil && s.active() {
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
	*heldPosition
	sink *WebhookSink
	// refused holds the rows answered 400 or 413 since the last accepted one.
	// The saved position stays before them until they are settled.
	refused []storedRow
	// recheck means the endpoint may have changed since it refused those
	// rows, so they are sent again before any of them is skipped.
	recheck bool
}

// deliverPending ships one batch of rows past the saved position, under the
// delivery lease. It reports whether the position moved.
//
// A row that keeps failing is retried for as long as this replica holds the
// lease, and later rows wait behind it. A row the endpoint refuses
// (deliveryRejected) is skipped only once the endpoint accepts a later row,
// which proves that the refusal is about that row. When nothing is accepted,
// s.refusing is set and the position stays before the refused rows.
func (s *WebhookSink) deliverPending(ctx context.Context) (bool, error) {
	if !s.active() {
		s.refusing = false
		return false, nil
	}
	held, ok, err := s.lease().begin(ctx)
	if err != nil {
		return false, err
	}
	if !ok {
		s.refusing = false
		return false, nil
	}
	events, err := pendingRows(ctx, s.store, held.cur.LastID, webhookBatch)
	if err != nil {
		return false, err
	}
	if len(events) == 0 {
		s.refusing = false
		return false, nil
	}
	p := &deliveryPass{heldPosition: held, sink: s, recheck: s.refusing}
	// Take or renew the lease only when there is something to send, so an
	// idle sink does not write to the database on every poll.
	if err = p.save(ctx, p.cur.LastID); err == nil {
		err = p.run(ctx, events)
	}
	s.refusing = len(p.refused) > 0
	if errors.Is(err, errLeaseLost) || errors.Is(err, errNoWebhookTarget) {
		err = nil
	}
	return p.moved, err
}

func (p *deliveryPass) run(ctx context.Context, events []storedRow) error {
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
func (p *deliveryPass) send(ctx context.Context, e storedRow) (deliveryResult, error) {
	s := p.sink
	if e.hash != "" && e.hash == s.lastSent {
		return deliverySent, nil // accepted before, but its position was not saved
	}
	backoff := s.tuning.backoffMin
	for {
		if !s.active() {
			return deliveryRetry, errNoWebhookTarget
		}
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

// newestEvent returns the newest stored row, or a zero row when there is none.
func (s *WebhookSink) newestEvent(ctx context.Context) (storedRow, error) {
	rows, err := readEvents(ctx, s.store,
		`SELECT `+storedRowColumns+` FROM audit_events ORDER BY id DESC LIMIT 1`)
	if err != nil || len(rows) == 0 {
		return storedRow{}, err
	}
	return rows[0], nil
}
