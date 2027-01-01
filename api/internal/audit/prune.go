package audit

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// ---- retention ----

// Prune removes the verified prefix strictly older than the cutoff. A fresh
// or uncertain timestamp retains that event and every later ID for review.
func (a *Auditor) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var prefix retentionPrefix
	err := a.chainTransaction(ctx, "prune", 30*time.Second, func(ctx context.Context, tx *sql.Tx) error {
		var err error
		prefix, err = a.purgeExpired(ctx, tx, cutoff)
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, s := range prefix.sinks {
		s.reportUndelivered(a.keepUndelivered)
	}
	return prefix.count, nil
}

// retentionSink is what a retention sweep needs to know about a durable sink.
type retentionSink struct {
	position deliveryPosition
	events   *prometheus.CounterVec
	// delivered is the id of the last row the sink is done with.
	delivered int64
	// undelivered counts the rows past the cutoff the sink still had to deliver.
	undelivered int64
}

func (a *Auditor) durableSinks() []retentionSink {
	var sinks []retentionSink
	// A receiver that is gone, maybe for good, must not hold rows forever.
	if a.webhook.durable() && a.webhook.expected() {
		sinks = append(sinks, retentionSink{position: webhookPosition, events: webhookEvents})
	}
	if a.s3.durable() {
		sinks = append(sinks, retentionSink{position: s3Position, events: s3Events})
	}
	return sinks
}

// reportUndelivered counts and logs what a sweep did with the rows the sink
// had not delivered.
func (s retentionSink) reportUndelivered(kept bool) {
	switch {
	case s.undelivered == 0:
	case kept:
		// The policy holds these rows until the sink takes them.
		s.events.WithLabelValues("retained").Add(float64(s.undelivered))
		slog.Warn("audit retention kept events the "+s.position.name+" has not delivered", "events", s.undelivered)
	default:
		// Retention outran an endpoint that stayed down for the whole
		// window: these rows are gone before the sink took them.
		s.events.WithLabelValues("dropped").Add(float64(s.undelivered))
		slog.Warn("audit retention removed events the "+s.position.name+" had not delivered", "events", s.undelivered)
	}
}

// RunRetention periodically prunes audit events older than the retention
// window, blocking until ctx is cancelled. A sweep runs immediately on start
// (a long-lived process shouldn't wait a full interval to first prune) and
// then every interval. A retention of zero or less disables retention and
// returns immediately, preserving the keep-forever default.
func (a *Auditor) RunRetention(ctx context.Context, retention, interval time.Duration, logger *slog.Logger) {
	if retention <= 0 {
		return
	}
	sweep := func() {
		cutoff := time.Now().Add(-retention)
		n, err := a.Prune(ctx, cutoff)
		if err != nil {
			return // chainTransaction reported the failed sweep.
		}
		if n > 0 {
			logger.Info("audit retention sweep",
				"deleted", n, "olderThan", cutoff.UTC().Format(time.RFC3339))
		}
	}
	sweep()
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}
