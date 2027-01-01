// Package audit records every mutating request to the API for later
// review by administrators. Records land in the audit_events table
// and are exposed via /admin/audit.
package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

const (
	// MaxAuditPageSize is the maximum number of audit events returned in a single page.
	MaxAuditPageSize = 500
	// DefaultAuditPageSize is the default number of audit events per page when
	// the client doesn't specify a limit or specifies an invalid one.
	DefaultAuditPageSize = 100
)

// Auditor records every API call into a tamper-evident log chain.
type Auditor struct {
	db      *db.Store
	sink    *slog.Logger // structured stdout sink; nil disables it
	webhook *WebhookSink // outbound HTTP push sink; nil disables it
	s3      *S3Sink      // S3 batch sink; nil disables it

	// keepUndelivered stops retention from pruning rows a durable sink
	// has not handled yet (see WithRetentionKeepUndelivered).
	keepUndelivered bool

	// admitted bounds all chain writers, including the one holding chain.
	admitted chan struct{}
	chain    chan struct{}

	late lateWrites // request events waiting for a turn to be written
}

// Option configures an Auditor.
type Option func(*Auditor)

// WithStdoutSink mirrors each audited event to logger as a structured log
// line, so cluster log aggregation (Loki/ELK/CloudWatch scraping the pod's
// stdout) captures the audit trail — the Kubernetes-native "external sink".
// A nil logger leaves the sink disabled (the default; events still land in
// the database).
func WithStdoutSink(logger *slog.Logger) Option {
	return func(a *Auditor) { a.sink = logger }
}

// WithRetentionKeepUndelivered makes retention keep every row the durable
// webhook or S3 sink has not delivered, however old: a long outage of either
// then grows the audit table instead of losing events. A row the webhook
// receiver refused for good (see deliveryRejected) counts as handled and can be
// pruned. It has no effect without a durable sink. Off by default.
func WithRetentionKeepUndelivered(keep bool) Option {
	return func(a *Auditor) { a.keepUndelivered = keep }
}

// WithWebhookSink pushes each audited event to an external HTTP endpoint. A nil
// sink leaves it disabled (the default). The sink's worker must be started
// (sink.Start) by the caller; see NewWebhookSink.
func WithWebhookSink(s *WebhookSink) Option {
	return func(a *Auditor) { a.webhook = s }
}

// WithS3Sink batches each audited event into NDJSON objects written to an
// S3-compatible endpoint. A nil sink leaves it disabled (the default). The
// sink's worker must be started (sink.Start) by the caller; see NewDurableS3Sink
// and NewS3Sink.
func WithS3Sink(s *S3Sink) Option {
	return func(a *Auditor) { a.s3 = s }
}

// New returns an Auditor configured with options.
func New(store *db.Store, opts ...Option) *Auditor {
	a := &Auditor{db: store, admitted: make(chan struct{}, 17), chain: make(chan struct{}, 1)}
	for _, o := range opts {
		o(a)
	}
	return a
}

// notifySinks hands a recorded event to the webhook and S3 sinks. Call it once
// per event, when it is known whether its row was stored.
func (a *Auditor) notifySinks(e Event, stored bool) {
	a.notifyWebhook(e, stored)
	a.notifyS3(e, stored)
}

// notifyWebhook hands a recorded event to the webhook sink. A durable sink
// delivers the committed row itself and only needs waking; an event whose
// row could not be written goes through the in-memory buffer instead, as does
// every event of a sink without a store.
func (a *Auditor) notifyWebhook(e Event, stored bool) {
	if a.webhook == nil {
		return
	}
	if stored && a.webhook.durable() {
		a.webhook.Wake()
		return
	}
	// Without a receiver this event has nowhere to wait: it has no row, and
	// the buffer would fill up on an install that never gets one.
	if a.webhook.active() {
		a.webhook.Enqueue(e)
	}
}

// notifyS3 is notifyWebhook for the S3 sink.
func (a *Auditor) notifyS3(e Event, stored bool) {
	if a.s3 == nil {
		return
	}
	if stored && a.s3.durable() {
		a.s3.Wake()
		return
	}
	a.s3.Enqueue(e)
}

// WriteSync performs a synchronous audit write directly from handler code,
// before the HTTP response is returned to the client. It is used by routes
// that cannot rely on the generic Middleware (e.g., routes with path
// parameters instead of query strings, or routes that need the audit event
// written before the response is sent per FR-006).
//
// WriteSync accepts the audit parameters: HTTP method, request path,
// composite target (server name or "server:captureId" for capture operations),
// a machine-readable reason for failures (empty on success), and the HTTP
// status code. Actor and client IP are extracted from the request context
// (set by Authenticate and ClientIPFromXFF middleware, respectively).
//
// WriteSync honors the caller's cancellation and deadline. Required-audit
// handlers return a generic error before releasing their response on failure.
// Callers recording a mutation already applied can keep its original response.
func (a *Auditor) WriteSync(ctx context.Context, method, path, target, reason string, status int) error {
	// Extract actor from context (set by auth.WithActorHolder).
	actor := "anonymous"
	if u := auth.UserFromContext(ctx); u != nil && u.Username != "" {
		actor = u.Username
	}
	return a.writeSync(ctx, actor, method, path, target, reason, status)
}

// CommitRoleDecision persists the OIDC decision with the user's primary role.
func (a *Auditor) CommitRoleDecision(ctx context.Context, tx *sql.Tx, method, path, target, reason string, status int) error {
	p, ok := auth.RoleAuditFromContext(ctx)
	if !ok || p.OperationID == "" {
		return errors.New("missing OIDC role decision provenance")
	}
	provenance, err := json.Marshal(p)
	if err != nil {
		return err
	}
	actor := "anonymous"
	if u := auth.UserFromContext(ctx); u != nil && u.Username != "" {
		actor = u.Username
	}
	return a.CommitChange(ctx, tx, Event{Actor: actor, Method: method, Path: path, Target: target, Reason: reason + " provenance=" + string(provenance), Status: status})
}

// WriteSyncAs is WriteSync with an explicit actor, for unauthenticated routes that still know who
// acted (the SFTP login names the account in the request body). Source is derived like WriteSync.
func (a *Auditor) WriteSyncAs(ctx context.Context, actor, method, path, target, reason string, status int) error {
	if actor == "" {
		actor = "anonymous"
	}
	return a.writeSync(ctx, actor, method, path, target, reason, status)
}

// writeSync is the shared body of WriteSync and WriteSyncAs. A request whose context carries an
// SFTP caller (spec 040) is recorded with source "sftp"; every other row keeps source empty.
func (a *Auditor) writeSync(ctx context.Context, actor, method, path, target, reason string, status int) error {
	source := ""
	if _, ok := auth.SFTPCallerFromContext(ctx); ok {
		source = "sftp"
	}

	// Extract client IP from context (set by ClientIPFromXFF middleware).
	// WriteSync relies on the client IP already being in the context; records
	// an empty IP if it is not.
	clientIP := middleware.GetClientIP(ctx)

	// Generate timestamp once so the audit row has a consistent time.
	ts := time.Now().UTC().Format(time.RFC3339)

	ev := Event{
		TS: ts, Actor: actor, Method: method, Path: path,
		Target: target, Status: status, IP: clientIP, Reason: reason, Source: source,
	}
	if err := a.insertChainedEvent(ctx, ev); err != nil {
		return fmt.Errorf("audit write: %w", err)
	}

	a.deliverCommitted(ev)
	return nil
}

// deliverCommitted fans a successfully persisted event out to configured sinks.
func (a *Auditor) deliverCommitted(ev Event) {
	if a.sink != nil {
		attrs := []any{
			"actor", ev.Actor, "method", ev.Method, "path", ev.Path,
			"target", ev.Target, "status", ev.Status, "ip", ev.IP, "reason", ev.Reason}
		if ev.Source != "" {
			attrs = append(attrs, "source", ev.Source)
		}
		a.sink.Info("audit", attrs...)
	}
	a.notifySinks(ev, true)
}

// ---- query API ----

// Event is an audit log entry.
type Event struct {
	ID     int64  `json:"id"`
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Target string `json:"target,omitempty"`
	Status int    `json:"status"`
	IP     string `json:"ip,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Source is the request source: "sftp" for SFTP endpoint requests, empty for dashboard requests.
	Source string `json:"source,omitempty"`
	// attribution is the verified scope of an event that waits for a late write.
	attribution Attribution
}

// Page returns the most recent events, oldest-first within the page.
// `before` is an ID cursor (exclusive); 0 means "from latest".
func (a *Auditor) Page(req *http.Request, limit int, before int64) ([]Event, error) {
	// Clamp the limit into a new variable so taint analysis recognizes it as bounded.
	pageSize := limit
	if pageSize <= 0 || pageSize > MaxAuditPageSize {
		pageSize = DefaultAuditPageSize
	}
	rows, err := a.db.DB.QueryContext(req.Context(),
		`SELECT id, ts, actor, method, path, COALESCE(target,''), status, COALESCE(ip,''), COALESCE(reason,''), COALESCE(source,'')
		 FROM audit_events
		 WHERE (CAST(? AS BIGINT) = 0 OR id < ?)
		 ORDER BY id DESC
		 LIMIT ?`, before, before, pageSize,
	)
	if err != nil {
		return nil, fmt.Errorf("query audit page: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Event, 0, pageSize)
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &e.Target, &e.Status, &e.IP, &e.Reason, &e.Source); err != nil {
			return nil, fmt.Errorf("read audit page: %w", err)
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit page: %w", err)
	}
	return out, nil
}

// WriteJSON is a convenience for handlers.
func WriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
