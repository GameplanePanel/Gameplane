package audit

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// Late writes.
//
// The chain has one writer, and a caller waits only briefly for its turn, so a
// burst of requests on slow storage leaves some of them without one. Their
// handlers have already run, so the middleware keeps these events in memory and
// writes them as soon as the writer is free. Only an attempt that never reached
// the database is taken here: one that did can have been committed, and writing
// it again could record the request twice.

const (
	// lateWriteMax bounds the waiting events. Past it an event is handled like
	// any other failed write.
	lateWriteMax   = 1024
	lateWritePause = 50 * time.Millisecond
	insertBudget   = 2 * time.Second
)

// writeOutcome says what became of an event's database row.
type writeOutcome int

const (
	writeFailed writeOutcome = iota
	writeStored
	// writeDeferred means the row is written later; the webhook and S3 sinks are notified then.
	writeDeferred
)

// lateWrites is the queue of deferred events. Its worker runs only while
// events wait.
type lateWrites struct {
	mu    sync.Mutex
	queue []Event
	idle  chan struct{} // closed when the running worker ends; nil without one
}

// neverWritten reports whether err guarantees that nothing reached the database.
func neverWritten(err error) bool {
	return errors.Is(err, errChainFull) || errors.Is(err, errChainBusy)
}

// insertOrDefer writes the event now, or queues it when no turn came in time.
func (a *Auditor) insertOrDefer(ctx context.Context, e Event) writeOutcome {
	err := a.tryInsert(ctx, e)
	if neverWritten(err) && a.deferWrite(ctx, e) {
		chainWrites.WithLabelValues("insert", "deferred").Inc()
		return writeDeferred
	}
	reportChainWrite("insert", err)
	if err != nil {
		return writeFailed
	}
	return writeStored
}

// tryInsert is insertChainedEvent without reporting the result.
func (a *Auditor) tryInsert(ctx context.Context, e Event) error {
	return a.runChainTransaction(ctx, "insert", insertBudget, func(ctx context.Context, tx *sql.Tx) error {
		return a.appendEvent(ctx, tx, e)
	})
}

// deferWrite queues the event and starts the worker if none runs. It reports
// false when the queue is full.
func (a *Auditor) deferWrite(ctx context.Context, e Event) bool {
	l := &a.late
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.queue) >= lateWriteMax {
		return false
	}
	e.attribution = currentAttribution(ctx)
	l.queue = append(l.queue, e)
	if l.idle == nil {
		l.idle = make(chan struct{})
		// The request ends before the worker does: keep only its values. Each
		// event brings its own attribution (see writeLate).
		go a.writeLate(context.WithoutCancel(ctx))
	}
	return true
}

// writeLate writes queued events in order until none is left.
func (a *Auditor) writeLate(ctx context.Context) {
	l := &a.late
	for {
		l.mu.Lock()
		if len(l.queue) == 0 {
			close(l.idle)
			l.idle = nil
			l.mu.Unlock()
			return
		}
		e := l.queue[0]
		l.mu.Unlock()

		// The worker's context belongs to the first deferred request. Index
		// this event under its own request's scope.
		eventCtx := withAttribution(ctx)
		attribute(eventCtx, e.attribution)
		err := a.tryInsert(eventCtx, e)
		if neverWritten(err) {
			time.Sleep(lateWritePause)
			continue
		}
		reportChainWrite("insert", err)
		a.notifySinks(e, err == nil)

		l.mu.Lock()
		l.queue = l.queue[1:]
		l.mu.Unlock()
	}
}

// WaitLateWrites waits until every deferred event is written, or ctx ends.
// Call it after the HTTP server has stopped. It reports whether none is left.
func (a *Auditor) WaitLateWrites(ctx context.Context) bool {
	a.late.mu.Lock()
	idle := a.late.idle
	a.late.mu.Unlock()
	if idle == nil {
		return true
	}
	select {
	case <-idle:
		return true
	case <-ctx.Done():
		return false
	}
}
