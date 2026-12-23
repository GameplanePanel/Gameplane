package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	errChainFull = errors.New("audit writer queue is full")
	// errChainBusy means the caller's turn did not come in time. Like
	// errChainFull it guarantees that nothing was written.
	errChainBusy = errors.New("audit writer is busy")
)

var chainWrites = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "gameplane_audit_store_operations_total",
	Help: "Audit database operations by operation and result (committed, deferred, rejected, timeout, canceled, failed).",
}, []string{"operation", "result"})

// chainTransaction runs one audit database operation and reports its result.
func (a *Auditor) chainTransaction(ctx context.Context, operation string, budget time.Duration, write func(context.Context, *sql.Tx) error) error {
	err := a.runChainTransaction(ctx, operation, budget, write)
	reportChainWrite(operation, err)
	return err
}

// reportChainWrite counts one finished operation and logs a failed one.
func reportChainWrite(operation string, err error) {
	result := "committed"
	switch {
	case errors.Is(err, errChainFull):
		result = "rejected"
	case errors.Is(err, context.DeadlineExceeded):
		result = "timeout"
	case errors.Is(err, context.Canceled):
		result = "canceled"
	case err != nil:
		result = "failed"
	}
	chainWrites.WithLabelValues(operation, result).Inc()
	if err != nil {
		// Driver errors can contain credentials, SQL values or event details.
		slog.Warn("audit database operation failed", "operation", operation, "result", result)
	}
}

// runChainTransaction serializes append and retention in this API process. Only
// the current writer can request a connection. Waiters run in their caller's
// goroutine and leave on cancellation. An attempt that reached the database is
// never replayed, because its outcome can be unknown.
func (a *Auditor) runChainTransaction(ctx context.Context, operation string, budget time.Duration, write func(context.Context, *sql.Tx) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case a.admitted <- struct{}{}:
		defer func() { <-a.admitted }()
	default:
		return errChainFull
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, 250*time.Millisecond)
	select {
	case a.chain <- struct{}{}:
		defer func() { <-a.chain }()
		err = waitCtx.Err()
	case <-waitCtx.Done():
		err = waitCtx.Err()
	}
	stopWaiting()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: %w", errChainBusy, err)
	}

	txCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	// Some drivers report a socket timeout or sql.ErrTxDone when the
	// transaction context expires. Preserve the cause for callers and metrics.
	defer func() {
		if err != nil && txCtx.Err() != nil {
			err = txCtx.Err()
		}
	}()
	tx, err := a.db.DB.BeginTx(txCtx, nil)
	if err != nil {
		return fmt.Errorf("begin audit %s: %w", operation, err)
	}
	defer func() { _ = tx.Rollback() }()
	// All replicas take this transaction-scoped lock before reading the head.
	// Ordinary readers remain concurrent with appends and pruning.
	if a.db.Driver == "postgres" {
		if _, err := tx.ExecContext(txCtx, "LOCK TABLE audit_events IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return fmt.Errorf("lock audit chain: %w", err)
		}
	}
	if err := write(txCtx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit audit %s: %w", operation, err)
	}
	return nil
}
