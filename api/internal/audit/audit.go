// Package audit records every mutating request to the API for later
// review by administrators. Records land in the audit_events table
// and are exposed via /admin/audit.
package audit

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/netguard"
)

const (
	// MaxAuditPageSize is the maximum number of audit events returned in a single page.
	MaxAuditPageSize = 500
	// DefaultAuditPageSize is the default number of audit events per page when
	// the client doesn't specify a limit or specifies an invalid one.
	DefaultAuditPageSize = 100
)

// webhookEvents counts audit-event webhook deliveries by outcome. A "dropped",
// "failed" or "rejected" delta is operationally important — it means the
// external audit mirror has a gap — so it's surfaced at /metrics (default
// registry, served by promhttp).
var webhookEvents = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "gameplane_audit_webhook_events_total",
	Help: "Audit-event webhook deliveries by result (sent, failed, rejected, dropped, retained).",
}, []string{"result"})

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

// webhookBuffer bounds how many unsent events the webhook sink holds before it
// starts dropping. Audit events are low-rate (one per mutating request), so a
// healthy endpoint never approaches this; the bound exists so a stalled
// endpoint can't grow memory without limit.
const webhookBuffer = 1024

// WebhookSink mirrors each audit event to an external HTTP endpoint by POSTing
// it as JSON. Delivery is fully decoupled from the request path, so a slow or
// unreachable endpoint never blocks — or fails — an audited request. The
// database stays the source of truth.
//
// A sink built with NewDurableWebhookSink (what the API runs) reads committed
// audit rows from a saved position and retries until the endpoint accepts
// them or refuses them for good; see webhook_delivery.go. A sink built with
// NewWebhookSink alone has no store: it ships events from a bounded in-memory
// buffer, once, best-effort. The durable sink keeps that buffer only for an
// event whose database write failed, which has no row to deliver from.
type WebhookSink struct {
	url    string
	auth   string // optional Authorization header value; "" omits the header
	client *http.Client
	ch     chan Event

	// Set by NewDurableWebhookSink (see webhook_delivery.go). With a store
	// the sink delivers committed audit rows from a saved position, and ch
	// only carries the rare event whose database write failed.
	store  *db.Store
	holder string
	wake   chan struct{}
	tuning webhookTuning

	// Owned by the delivery worker, never touched by another goroutine.
	refusing bool   // the endpoint refused every row of the last pass
	lastSent string // chain hash of the newest row the endpoint accepted
	unstored *Event // rowless event waiting for its next attempt
}

// NewWebhookSink returns a sink that POSTs audit events as JSON to url.
// authHeader, when non-empty, is sent verbatim as the Authorization header
// (e.g. "Bearer <token>"). Call Start to launch the delivery worker.
func NewWebhookSink(url, authHeader string) *WebhookSink {
	return &WebhookSink{
		url:    url,
		auth:   authHeader,
		client: &http.Client{Timeout: 5 * time.Second, CheckRedirect: keepPOST},
		ch:     make(chan Event, webhookBuffer),
	}
}

// keepPOST follows only the redirects that repeat the POST (307, 308). The
// client turns a redirected POST into a GET without a body on 301, 302 and
// 303: the page behind it, such as a login form, can answer 200 to that GET
// and the event would count as sent. Such an answer is returned as it is, so
// it counts as a failed attempt.
func keepPOST(req *http.Request, via []*http.Request) error {
	if req.Method != http.MethodPost {
		return http.ErrUseLastResponse
	}
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return nil
}

// RequireHTTPS refuses a webhook URL that is not https and makes every
// delivery, redirect hops included, https only (docs/security.md "URLs that
// carry credentials"): the URL may come with an Authorization header and
// every event is sent to it. The chart's bundled syslog bridge is the only
// sink that skips this call, an in-cluster link until the internal links get
// TLS.
func (s *WebhookSink) RequireHTTPS() error {
	if err := netguard.RequireHTTPS(s.url); err != nil {
		return fmt.Errorf("audit webhook url must be https: %w", err)
	}
	s.client.Transport = netguard.HTTPSOnly(s.client.Transport)
	return nil
}

// Enqueue hands an event to the worker without ever blocking. When the buffer
// is full (a stalled endpoint backing up), the event is dropped and counted —
// a dropped mirror leaves a hole in the external trail, so it must be visible.
func (s *WebhookSink) Enqueue(e Event) {
	select {
	case s.ch <- e:
	default:
		webhookEvents.WithLabelValues("dropped").Inc()
	}
}

// Start runs the delivery worker until ctx is cancelled, then best-effort
// drains whatever is already buffered within a short deadline. It blocks; run
// it in a goroutine.
func (s *WebhookSink) Start(ctx context.Context) {
	if s.durable() {
		s.runDurable(ctx)
		s.drain(ctx)
		return
	}
	for {
		select {
		case <-ctx.Done():
			s.drain(ctx)
			return
		case e := <-s.ch:
			s.post(ctx, e)
		}
	}
}

// drain ships already-buffered events on shutdown, bounded by a short deadline
// so a wedged endpoint can't stall process exit.
func (s *WebhookSink) drain(ctx context.Context) {
	drainCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if s.unstored != nil {
		s.post(drainCtx, *s.unstored)
		s.unstored = nil
	}
	for {
		select {
		case e := <-s.ch:
			s.post(drainCtx, e)
		case <-drainCtx.Done():
			return
		default:
			return
		}
	}
}

// post delivers one event. It uses context.WithoutCancel to detach from the
// worker's lifecycle context: at shutdown the select in Start can still pick a
// buffered event after ctx is cancelled, and a cancelled context would fail
// that delivery even though the event could have been shipped. The client
// timeout still bounds each attempt.
//
// context.WithoutCancel strips any deadline as well as cancellation, so a
// bare WithoutCancel(ctx) here would silently undo drain's 2s budget on the
// shutdown path. Re-apply ctx's own deadline (if any) to the detached
// context so drain's bound still holds; the normal Start path has no
// deadline on ctx, so this is a no-op there.
func (s *WebhookSink) post(ctx context.Context, e Event) deliveryResult {
	result := s.deliver(ctx, e, "")
	if result == deliveryRejected {
		webhookEvents.WithLabelValues("rejected").Inc()
		slog.Error("audit webhook refused an event that has no stored row; skipping it")
	}
	return result
}

// deliveryResult is the outcome of one delivery attempt.
type deliveryResult int

const (
	// deliveryRetry means the attempt failed in a way a later one may not.
	deliveryRetry deliveryResult = iota
	// deliverySent means the endpoint accepted the event.
	deliverySent
	// deliveryRejected means the endpoint answered 400 or 413. Either it can
	// never accept this event, or it is misconfigured and refuses all of them;
	// deliverPending tells the two apart. The caller counts this outcome.
	deliveryRejected
)

// deliver makes one delivery attempt and reports its outcome. hash is the
// stored row's chain hash; with a non-empty hash the payload carries the row
// id and hash so a receiver can drop a repeated delivery.
func (s *WebhookSink) deliver(ctx context.Context, e Event, hash string) deliveryResult {
	reqCtx := context.WithoutCancel(ctx)
	if dl, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(reqCtx, time.Until(dl))
		defer cancel()
	}
	payload := webhookPayload{
		TS: e.TS, Actor: e.Actor, Method: e.Method, Path: e.Path,
		Target: e.Target, Status: e.Status, IP: e.IP, Reason: e.Reason, Source: e.Source,
	}
	if hash != "" {
		payload.ID, payload.Hash = e.ID, hash
	}
	body, err := json.Marshal(payload)
	if err != nil {
		webhookEvents.WithLabelValues("failed").Inc()
		slog.Warn("audit webhook marshal failed", "err", err)
		return deliveryRetry
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		webhookEvents.WithLabelValues("failed").Inc()
		slog.Warn("audit webhook build request failed", "err", err)
		return deliveryRetry
	}
	req.Header.Set("Content-Type", "application/json")
	if hash != "" {
		req.Header.Set("Idempotency-Key", hash)
	}
	if s.auth != "" {
		req.Header.Set("Authorization", s.auth)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		webhookEvents.WithLabelValues("failed").Inc()
		slog.Warn("audit webhook post failed", "err", redactURLErr(err))
		return deliveryRetry
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge {
		slog.Warn("audit webhook refused event", "status", resp.StatusCode, "id", e.ID)
		return deliveryRejected
	}
	if resp.StatusCode >= 300 {
		webhookEvents.WithLabelValues("failed").Inc()
		slog.Warn("audit webhook non-2xx", "status", resp.StatusCode, "id", e.ID)
		return deliveryRetry
	}
	webhookEvents.WithLabelValues("sent").Inc()
	return deliverySent
}

// redactURLErr drops the request URL from an HTTP client error so a token in
// the webhook URL never reaches the logs.
func redactURLErr(err error) error {
	var uerr *url.Error
	if errors.As(err, &uerr) {
		return uerr.Err
	}
	return err
}

// webhookPayload is the JSON shipped to the webhook. ID and Hash are the
// stored row's id and chain hash, set on durable deliveries so a receiver can
// recognise a repeated delivery; an event sent without a stored row has
// neither.
type webhookPayload struct {
	ID     int64  `json:"id,omitempty"`
	Hash   string `json:"hash,omitempty"`
	TS     string `json:"ts"`
	Actor  string `json:"actor"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Target string `json:"target,omitempty"`
	Status int    `json:"status"`
	IP     string `json:"ip,omitempty"`
	Reason string `json:"reason,omitempty"`
	Source string `json:"source,omitempty"`
}

// New returns an Auditor configured with options.
func New(store *db.Store, opts ...Option) *Auditor {
	a := &Auditor{db: store, admitted: make(chan struct{}, 17), chain: make(chan struct{}, 1)}
	for _, o := range opts {
		o(a)
	}
	return a
}

// ---- tamper-evidence (hash chain) ----
//
// Every row inserted after migration 005 carries prev_hash (the previous
// row's hash) and hash = SHA-256(prev_hash || canonical(row)). A DB-level
// UPDATE changes a row's content without recomputing hash, and a DELETE
// removes a link entirely — both break the chain, which Verify detects by
// re-walking it and recomputing each hash. Rows written before migration 005
// have NULL prev_hash/hash; the chain simply starts fresh at the first row
// inserted afterward (see previousHash).
//
// Walking the surviving chain alone has a blind spot: deleting the newest
// row(s) (`DELETE FROM audit_events WHERE id > N`) leaves every remaining
// row's prev_hash/hash link intact, since nothing downstream of the deleted
// rows exists to notice they're gone. audit.head (see below) closes that
// case by anchoring the chain's far end the same way audit.checkpoint
// anchors its near end.
//
// Neither anchor defeats an attacker with DB write access who also
// recomputes and rewrites them — see the threat-model note in
// docs/security.md. This mechanism is aimed at naive in-DB tampering
// (UPDATE/DELETE that doesn't also patch the config table) and accidental
// corruption, not a knowledgeable adversary.

// chainConfigKey is the config-table key Prune writes a checkpoint under
// before deleting rows, so Verify can resume the chain across a retention
// sweep instead of needing every historical row kept forever.
const chainConfigKey = "audit.checkpoint"

// chainCheckpoint is the JSON value stored under chainConfigKey: the id and
// hash of the newest row a retention sweep is about to delete. Verify starts
// just after ID, trusting Hash as the prev_hash of the first surviving row —
// it doesn't reappear in the table, but its hash needs to be remembered for
// the link into what does survive to still check out.
type chainCheckpoint struct {
	ID   int64  `json:"id"`
	Hash string `json:"hash"`
}

// headConfigKey is the config-table key insertChained upserts, in the same
// transaction as every row insert, recording the newest row's id + hash.
//
// It exists to catch tail truncation: a DELETE that removes only the newest
// row(s) leaves every surviving row's prev_hash link intact, so walking the
// chain from audit.checkpoint alone reports no break. The head anchors the
// chain's *new* boundary the same way audit.checkpoint anchors the *old* one
// (see Prune) — together they bound the surviving rows on both ends. Prune
// only ever deletes rows older than its cutoff and writes chainConfigKey,
// never headConfigKey, so the two coexist without either clobbering the
// other.
const headConfigKey = "audit.head"

// chainHead is the JSON value stored under headConfigKey: the id and hash of
// the newest row as of the most recent insert.
type chainHead struct {
	LastID int64  `json:"lastID"`
	Hash   string `json:"hash"`
}

// writeConfigTx upserts value under key inside tx, using the same
// insert-or-update-on-conflict shape as every other config-table write.
func writeConfigTx(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO config(key, value, updated_at)
		 VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET
		     value      = excluded.value,
		     updated_at = excluded.updated_at`,
		key, value, db.NowTimestamp(),
	)
	return err
}

// canonicalize serializes the chained fields of an event into an
// unambiguous byte string. Each field is prefixed with its own length so
// that no delimiter embedded in attacker-influenced content (path, actor,
// ip, ...) can make two different rows canonicalize to the same bytes.
//
// The Reason field is included in the hash only when non-empty. This maintains
// backward compatibility with pre-migration rows (which have NULL/empty Reason):
// their hash was computed without Reason, and Verify must reproduce that
// bit-for-bit. A non-empty Reason changes the hash, so two rows differing
// only in Reason will hash differently (after the migration 007_audit_reason.sql
// lands). This preserves both the integrity of pre-migration rows and the
// security of post-migration ones.
func canonicalize(e Event) []byte {
	var buf bytes.Buffer
	field := func(s string) {
		fmt.Fprintf(&buf, "%d:", len(s))
		buf.WriteString(s)
	}
	field(e.TS)
	field(e.Actor)
	field(e.Method)
	field(e.Path)
	field(e.Target)
	field(strconv.Itoa(e.Status))
	field(e.IP)
	// Only include Reason in the canonical form if it is non-empty.
	// Empty Reason must serialize identically to pre-migration rows (no Reason field at all).
	// Source (spec 040) is appended after the Reason slot. When Source is set the Reason
	// slot is always written, even if empty ("0:"), so Reason="sftp" and Source="sftp" can
	// never canonicalize to the same bytes. Rows without Source are unchanged.
	if e.Reason != "" || e.Source != "" {
		field(e.Reason)
	}
	if e.Source != "" {
		field(e.Source)
	}
	return buf.Bytes()
}

// computeHash chains prevHash into the SHA-256 of the canonicalized row, so
// altering any field of the row, or splicing in a different predecessor,
// changes the result.
func computeHash(prevHash string, e Event) string {
	h := sha256.New()
	h.Write([]byte(prevHash))
	h.Write(canonicalize(e))
	return hex.EncodeToString(h.Sum(nil))
}

// insertChainedEvent appends one row to audit_events, chaining it to the
// previous row's hash so a later DB-level UPDATE or DELETE against
// audit_events is detectable via Verify. It also upserts audit.head (see
// headConfigKey) in the same transaction, so the newest-row anchor Verify
// checks against is never out of sync with what was actually committed.
//
// chainTransaction bounds local waiters and serializes PostgreSQL writers across API replicas.
func (a *Auditor) insertChainedEvent(ctx context.Context, e Event) error {
	return a.chainTransaction(ctx, "insert", insertBudget, func(ctx context.Context, tx *sql.Tx) error {
		return a.appendEvent(ctx, tx, e)
	})
}

// nullIfEmpty binds an empty string as SQL NULL, so dashboard rows keep source NULL.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (a *Auditor) appendEvent(ctx context.Context, tx *sql.Tx, e Event) error {
	prevHash, err := a.previousHash(ctx, tx)
	if err != nil {
		return fmt.Errorf("read previous audit hash: %w", err)
	}

	hash := computeHash(prevHash, e)

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO audit_events(ts, actor, method, path, target, status, ip, reason, source, prev_hash, hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.TS, e.Actor, e.Method, e.Path, e.Target, e.Status, e.IP, e.Reason, nullIfEmpty(e.Source), prevHash, hash,
	); err != nil {
		return fmt.Errorf("insert audit event: %w", err)
	}

	// Read back the id of the row just inserted rather than relying on
	// driver-specific LastInsertId support (pgx's stdlib driver doesn't
	// implement it): this SELECT runs inside the same tx, guarded by
	// the chain gate, so it sees the row this call just inserted.
	var newID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT id FROM audit_events ORDER BY id DESC LIMIT 1`,
	).Scan(&newID); err != nil {
		return fmt.Errorf("read new audit row id: %w", err)
	}

	head, err := json.Marshal(chainHead{LastID: newID, Hash: hash})
	if err != nil {
		return fmt.Errorf("encode audit head: %w", err)
	}
	if err := writeConfigTx(ctx, tx, headConfigKey, string(head)); err != nil {
		return fmt.Errorf("write audit head: %w", err)
	}
	if a.webhook.durable() {
		if err := webhookPosition.ensureTx(ctx, tx, newID); err != nil {
			return err
		}
	}
	if a.s3.durable() {
		if err := s3Position.ensureTx(ctx, tx, newID); err != nil {
			return err
		}
	}

	return nil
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
	a.webhook.Enqueue(e)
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

// previousHash returns the hash to chain the next insert from: the current
// latest row's hash, the latest retention checkpoint's hash if the table has
// been pruned to empty (or the latest row predates this feature and carries
// no hash), or "" (genesis) if neither exists yet.
func (a *Auditor) previousHash(ctx context.Context, tx *sql.Tx) (string, error) {
	var hash sql.NullString
	err := tx.QueryRowContext(ctx,
		`SELECT hash FROM audit_events ORDER BY id DESC LIMIT 1`,
	).Scan(&hash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Empty table: fresh install, or every row was just pruned. Either
		// way, fall through to the checkpoint below.
	case err != nil:
		return "", err
	default:
		if hash.Valid && hash.String != "" {
			return hash.String, nil
		}
		// The latest row predates this feature (migrated in with a NULL
		// hash): the chain restarts here at genesis.
		return "", nil
	}

	raw, ok, err := db.ConfigValueTx(ctx, tx, chainConfigKey)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", nil
	}
	var cp chainCheckpoint
	if err := json.Unmarshal([]byte(raw), &cp); err != nil {
		return "", fmt.Errorf("decode audit checkpoint: %w", err)
	}
	return cp.Hash, nil
}

// VerifyResult is the outcome of walking the audit_events hash chain.
type VerifyResult struct {
	OK         bool   `json:"ok"`
	FirstBadID int64  `json:"firstBadId,omitempty"`
	Checked    int64  `json:"checked"`
	Message    string `json:"message"`
}

// Verify walks the audit_events hash chain from the latest retention
// checkpoint (or genesis, if the table has never been pruned), recomputing
// each row's hash. It checks both that a row's stored hash matches its
// current content (an UPDATE would change the content without updating the
// hash) and that its prev_hash matches the previous row's hash (a DELETE, or
// an inserted/reordered row, breaks that link). It stops and reports at the
// first break; rows written before migration 005 (NULL hash) are treated as
// pre-chain history, not breaks.
//
// Walking the chain can't see a truncated tail on its own (nothing survives
// to complain about a missing successor), so after the walk it separately
// checks audit.head — see verifyHead.
func (a *Auditor) Verify(ctx context.Context) (VerifyResult, error) {
	// Read the checkpoint, rows and head from the same point in time even
	// when another replica is writing or pruning the chain.
	var opts *sql.TxOptions
	if a.db.Driver == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	tx, err := a.db.DB.BeginTx(ctx, opts)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("begin audit verification: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	expectedPrev := ""
	var afterID int64

	if raw, ok, err := db.ConfigValueTx(ctx, tx, chainConfigKey); err != nil {
		return VerifyResult{}, fmt.Errorf("load audit checkpoint: %w", err)
	} else if ok {
		var cp chainCheckpoint
		if err := json.Unmarshal([]byte(raw), &cp); err != nil {
			return VerifyResult{}, fmt.Errorf("decode audit checkpoint: %w", err)
		}
		expectedPrev = cp.Hash
		afterID = cp.ID
	}

	rows, err := tx.QueryContext(ctx,
		`SELECT id, ts, actor, method, path, COALESCE(target,''), status, COALESCE(ip,''), COALESCE(reason,''), COALESCE(source,''), COALESCE(prev_hash,''), COALESCE(hash,'')
		 FROM audit_events
		 WHERE id > ? AND hash IS NOT NULL AND hash <> ''
		 ORDER BY id ASC`, afterID,
	)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("query audit chain: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var checked int64
	for rows.Next() {
		var e Event
		var prevHash, hash string
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &e.Target, &e.Status, &e.IP, &e.Reason, &e.Source, &prevHash, &hash); err != nil {
			return VerifyResult{}, fmt.Errorf("scan audit row: %w", err)
		}
		checked++
		if prevHash != expectedPrev {
			return VerifyResult{
				OK: false, FirstBadID: e.ID, Checked: checked,
				Message: fmt.Sprintf("row %d: prev_hash does not match the previous row's hash (a row was inserted, deleted, or reordered)", e.ID),
			}, nil
		}
		if want := computeHash(prevHash, e); want != hash {
			return VerifyResult{
				OK: false, FirstBadID: e.ID, Checked: checked,
				Message: fmt.Sprintf("row %d: stored hash does not match its recomputed content (the row was modified)", e.ID),
			}, nil
		}
		expectedPrev = hash
	}
	if err := rows.Err(); err != nil {
		return VerifyResult{}, fmt.Errorf("iterate audit chain: %w", err)
	}
	// Finish reading before the next query on this transaction.
	if err := rows.Close(); err != nil {
		return VerifyResult{}, fmt.Errorf("close audit chain rows: %w", err)
	}

	if brk, err := verifyHead(ctx, tx, afterID, checked); err != nil {
		return VerifyResult{}, err
	} else if brk != nil {
		return *brk, nil
	}

	return VerifyResult{OK: true, Checked: checked, Message: "audit chain intact"}, nil
}

// verifyHead checks the audit.head anchor written by insertChained, closing
// the gap the chain walk above can't see: DELETE FROM audit_events WHERE
// id > N removes only the newest row(s), so every surviving row's prev_hash
// link still checks out and the walk reports no break. The head remembers
// what the newest row was as of the last insert; if that row is now gone,
// or its content no longer matches, the tail was truncated (or otherwise
// altered) after the fact.
//
// checkpointID is the current audit.checkpoint boundary (0 if none). A head
// at or before that boundary refers to a row a legitimate Prune has since
// checkpointed and removed — the checkpoint itself already vouches for that
// row, so it is not treated as a break (this is what makes a full-table
// prune, which deletes even the row the head points at, a non-event rather
// than a false positive).
func verifyHead(ctx context.Context, tx *sql.Tx, checkpointID, checked int64) (*VerifyResult, error) {
	raw, ok, err := db.ConfigValueTx(ctx, tx, headConfigKey)
	if err != nil {
		return nil, fmt.Errorf("load audit head: %w", err)
	}
	if !ok {
		// Fresh install, or a legacy DB with no post-migration insert yet:
		// nothing to anchor against.
		return nil, nil
	}
	var head chainHead
	if err := json.Unmarshal([]byte(raw), &head); err != nil {
		return nil, fmt.Errorf("decode audit head: %w", err)
	}
	if head.LastID <= checkpointID {
		return nil, nil
	}

	var hash string
	err = tx.QueryRowContext(ctx,
		`SELECT COALESCE(hash,'') FROM audit_events WHERE id = ?`, head.LastID,
	).Scan(&hash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return &VerifyResult{
			OK: false, FirstBadID: head.LastID, Checked: checked,
			Message: fmt.Sprintf("row %d: recorded as the chain's newest row but is now missing (the tail was truncated)", head.LastID),
		}, nil
	case err != nil:
		return nil, fmt.Errorf("read audit head row: %w", err)
	}
	if hash != head.Hash {
		return &VerifyResult{
			OK: false, FirstBadID: head.LastID, Checked: checked,
			Message: fmt.Sprintf("row %d: recorded as the chain's newest row but its hash no longer matches (the row was modified)", head.LastID),
		}, nil
	}
	return nil, nil
}

// recordedKey is the context key for the per-request "already audited" flag.
type recordedKey struct{}

// MarkRecorded tells Middleware that the handler has already written this
// request's audit row itself (via Auditor.WriteSync), so the generic row must
// not be added on top of it. Call it only after WriteSync returned nil: if the
// explicit write failed, leaving the flag unset lets Middleware record the
// request as a fallback instead of leaving a hole in the trail. It is a no-op
// on a context that did not pass through Middleware.
func MarkRecorded(ctx context.Context) {
	if f, ok := ctx.Value(recordedKey{}).(*atomic.Bool); ok {
		f.Store(true)
	}
}

// unroutedKey is the context key for the per-request "no route matched" flag.
type unroutedKey struct{}

// MarkUnrouted tells Middleware that the router found no route for this
// request, so no audit row is written for it. It is a no-op on a context that
// did not pass through Middleware.
func MarkUnrouted(ctx context.Context) {
	if f, ok := ctx.Value(unroutedKey{}).(*atomic.Bool); ok {
		f.Store(true)
	}
}

// NotFound is the router's NotFound handler: it answers 404 and marks the
// request unrouted. Set it with r.NotFound before mounting subrouters, which
// inherit it.
func NotFound(w http.ResponseWriter, req *http.Request) {
	MarkUnrouted(req.Context())
	http.NotFound(w, req)
}

// MethodNotAllowed is the router's MethodNotAllowed handler: it answers 405
// and marks the request unrouted. Set it with r.MethodNotAllowed before
// mounting subrouters, which inherit it.
func MethodNotAllowed(w http.ResponseWriter, req *http.Request) {
	MarkUnrouted(req.Context())
	// chi's default 405 handler lists the allowed methods; keep that (RFC
	// 9110 15.5.6) by asking the root router which methods match the path.
	if rctx := chi.RouteContext(req.Context()); rctx != nil && rctx.Routes != nil {
		for _, m := range allowCandidates {
			if rctx.Routes.Match(chi.NewRouteContext(), m, req.URL.Path) {
				w.Header().Add("Allow", m)
			}
		}
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

var allowCandidates = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut,
	http.MethodPatch, http.MethodDelete, http.MethodOptions,
}

// Bounds on attacker-influenced strings stored in one middleware audit row.
const (
	maxAuditPathBytes   = 512
	maxAuditTargetBytes = 512
)

// truncateUTF8 cuts s to at most max bytes without splitting a UTF-8 rune.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}

// Middleware logs every mutating request after the handler returns.
// Reads and health probes are skipped to keep the audit log signal-dense.
// A request whose handler called MarkRecorded is skipped too: its own
// synchronous row (which also carries the failure reason and the composite
// target) is the single record of that request.
func Middleware(a *Auditor) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			// Install an actor holder before the chain runs. Authenticate
			// sets it on this same context; the user it puts on a child
			// context never propagates back up here, which is why audit
			// rows used to record "anonymous" for authenticated actions.
			ctx, holder := auth.WithActorHolder(req.Context())
			recorded := new(atomic.Bool)
			ctx = context.WithValue(ctx, recordedKey{}, recorded)
			unrouted := new(atomic.Bool)
			ctx = context.WithValue(ctx, unroutedKey{}, unrouted)
			req = req.WithContext(ctx)
			rw := &responseRecorder{ResponseWriter: w, status: 200}
			// Record the request even when the handler panics: it may have
			// changed something before that. The panic is not recovered here,
			// so it reaches the Recoverer outside with its stack intact.
			completed := false
			defer func() {
				if !completed {
					rw.status = http.StatusInternalServerError
				}
				a.recordRequest(req, holder, rw.status, recorded.Load(), unrouted.Load())
			}()
			next.ServeHTTP(rw, req)
			completed = true
		})
	}
}

// recordRequest writes the generic audit row of one finished request and hands
// the event to the external sinks. recorded and unrouted are the flags set by
// MarkRecorded and MarkUnrouted.
func (a *Auditor) recordRequest(req *http.Request, holder *auth.ActorHolder, status int, recorded, unrouted bool) {
	ctx := req.Context()
	if !shouldLog(req) || recorded {
		return
	}
	// Requests the router did not route (404/405 from NotFound or
	// MethodNotAllowed, at the root or in a mounted subrouter) carry
	// attacker-chosen paths and no business action; skip them so a
	// flood of unknown paths cannot fill the audit table. An
	// unauthenticated request under an authenticated group is
	// answered 401 by Authenticate before routing and is still
	// recorded as an anonymous attempt.
	if unrouted {
		return
	}
	actor := "anonymous"
	if name := holder.Name(); name != "" {
		actor = name
	} else if u := auth.UserFromContext(ctx); u != nil && u.Username != "" {
		// Fallback for callers that put the user directly on this
		// context instead of via the actor holder. In the normal
		// chain Authenticate fills the holder, so this never overrides
		// it; in production the authenticated user lives on a child
		// context the audit middleware can't see, so this stays nil.
		actor = u.Username
	}
	// source is "sftp" for requests authenticated by an SFTP session (spec 040).
	// A handler may record a more specific target (SFTP file routes name the
	// cluster, namespace, server and paths); dashboard rows keep the ?name= query.
	source := holder.Source()
	target := req.URL.Query().Get("name")
	if t := holder.Target(); t != "" {
		target = t
	}
	// Stamp once so the DB row, stdout line, and webhook payload all
	// agree on the event time.
	ts := time.Now().UTC().Format(time.RFC3339)

	// Extract the client IP from context (set by ClientIPFromXFF middleware).
	// Fall back to the host portion of RemoteAddr if not set, so audit
	// records stay consistent when the middleware is absent (e.g., in tests).
	clientIP := middleware.GetClientIP(ctx)
	if clientIP == "" {
		// Fallback: extract host from RemoteAddr. net.SplitHostPort handles
		// both IPv4:port and [IPv6]:port forms correctly; for bare addresses
		// (no port), it returns an error and we use the original.
		host, _, err := net.SplitHostPort(req.RemoteAddr)
		if err != nil {
			// No port separator found, use the whole RemoteAddr as the client IP.
			clientIP = req.RemoteAddr
		} else {
			clientIP = host
		}
	}

	// Redact share link tokens from the path for audit logging.
	// Share tokens are credentials; record the request structure without the token.
	path := truncateUTF8(redactShareToken(req.URL.Path), maxAuditPathBytes)
	target = truncateUTF8(target, maxAuditTargetBytes)

	// The handler has already run. Keep its audit attempt on client
	// disconnect, but never extend the request's original deadline.
	writeCtx := context.WithoutCancel(ctx)
	if deadline, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		writeCtx, cancel = context.WithDeadline(writeCtx, deadline)
		defer cancel()
	}
	ev := Event{
		TS: ts, Actor: actor, Method: req.Method, Path: path,
		Target: target, Status: status, IP: clientIP, Source: source,
	}
	outcome := a.insertOrDefer(writeCtx, ev)
	if a.sink != nil {
		attrs := []any{
			"actor", actor, "method", req.Method, "path", path,
			"target", target, "status", status, "ip", clientIP}
		if source != "" {
			attrs = append(attrs, "source", source)
		}
		a.sink.Info("audit", attrs...)
	}
	if outcome != writeDeferred {
		a.notifySinks(ev, outcome == writeStored)
	}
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

	// Best-effort fan-out to external sinks (same as Middleware).
	if a.sink != nil {
		attrs := []any{
			"actor", actor, "method", method, "path", path,
			"target", target, "status", status, "ip", clientIP, "reason", reason}
		if source != "" {
			attrs = append(attrs, "source", source)
		}
		a.sink.Info("audit", attrs...)
	}
	a.notifySinks(ev, true)

	return nil
}

func shouldLog(req *http.Request) bool {
	switch req.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	switch {
	case req.URL.Path == "/healthz", req.URL.Path == "/metrics":
		return false
	case req.URL.Path == "/sftp/v1/sessions/check":
		// Endpoints poll this route every 30 seconds; it is not an audit event.
		return false
	case req.URL.Path == "/sftp/v1/sessions/end":
		// Session housekeeping by the endpoint, like sessions/check.
		return false
	case strings.HasPrefix(req.URL.Path, "/auth/oidc/"):
		// Login events are audited only on success via the session
		// creation path; OIDC callbacks themselves are too noisy.
		return false
	}
	return true
}

// redactShareToken replaces the share link token in paths like /shares/{token}
// and /shares/{token}/start with a placeholder, so audit logs record the
// request structure without exposing the credential.
func redactShareToken(path string) string {
	if !strings.HasPrefix(path, "/shares/") {
		return path
	}
	// Extract everything after /shares/ (the token and any trailing path).
	rest := strings.TrimPrefix(path, "/shares/")
	// Find the first / to separate token from trailing path.
	slashIdx := strings.IndexByte(rest, '/')
	if slashIdx < 0 {
		// No trailing path, just /shares/{token}
		return "/shares/<token>"
	}
	// /shares/{token}/something — preserve the trailing path
	return "/shares/<token>" + rest[slashIdx:]
}

type responseRecorder struct {
	http.ResponseWriter
	status int
}

func (r *responseRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Hijack forwards to the underlying writer. Without this, the embedded
// interface hides the concrete writer's Hijacker and every WebSocket
// upgrade behind this middleware fails with 501 (websocket.Accept
// type-asserts http.Hijacker).
func (r *responseRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hj, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("audit: underlying ResponseWriter does not implement http.Hijacker")
	}
	return hj.Hijack()
}

// Flush forwards so streaming responses keep working through the
// recorder.
func (r *responseRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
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
		 WHERE (? = 0 OR id < ?)
		 ORDER BY id DESC
		 LIMIT ?`, before, before, pageSize,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]Event, 0, pageSize)
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &e.Target, &e.Status, &e.IP, &e.Reason, &e.Source); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// StreamFilter narrows an export. The zero value streams everything.
//
// It deliberately mirrors the dashboard's audit-page filters so an export
// contains exactly the rows the operator is looking at — the page filters
// client-side over the pages it has scrolled, which is a different (and
// smaller) set than the table holds.
type StreamFilter struct {
	Since  string // RFC3339 lower bound, inclusive; "" = unbounded
	Until  string // RFC3339 upper bound, inclusive; "" = unbounded
	Actor  string // case-insensitive substring; "" = any
	Method string // exact HTTP method; "" = any
	// StatusMin/StatusMax bound the HTTP status inclusively. StatusMax == 0 means no status filter.
	StatusMin int
	StatusMax int
}

// likeEscape neutralizes the LIKE wildcards so an actor containing "%" or
// "_" matches literally instead of broadening the export.
func likeEscape(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

// Stream invokes fn for every audit event matching f, oldest-first. It
// iterates rows rather than buffering, so the whole table can be exported
// without holding it in memory. ts is stored as fixed-width RFC3339 (see
// Middleware), so the lexicographic comparison is chronological — no per-row
// parsing, and it stays portable across the sqlite and pgx drivers.
func (a *Auditor) Stream(ctx context.Context, f StreamFilter, fn func(Event) error) error {
	actorPattern := "%" + likeEscape(strings.ToLower(f.Actor)) + "%"
	rows, err := a.db.DB.QueryContext(ctx,
		`SELECT id, ts, actor, method, path, COALESCE(target,''), status, COALESCE(ip,''), COALESCE(reason,''), COALESCE(source,'')
		 FROM audit_events
		 WHERE (? = '' OR ts >= ?) AND (? = '' OR ts <= ?)
		   AND (? = '' OR LOWER(actor) LIKE ? ESCAPE '\')
		   AND (? = '' OR method = ?)
		   AND (? = 0 OR (status >= ? AND status <= ?))
		 ORDER BY id ASC`,
		f.Since, f.Since, f.Until, f.Until,
		f.Actor, actorPattern,
		f.Method, f.Method,
		f.StatusMax, f.StatusMin, f.StatusMax,
	)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.TS, &e.Actor, &e.Method, &e.Path, &e.Target, &e.Status, &e.IP, &e.Reason, &e.Source); err != nil {
			return err
		}
		if err := fn(e); err != nil {
			return err
		}
	}
	return rows.Err()
}

// ---- retention ----

// Prune deletes audit events whose ts predates the cutoff and returns the
// number of rows removed. ts is stored as RFC3339 (see Middleware), a
// fixed-width zero-padded UTC format, so a lexicographic "<" comparison is
// also a chronological one — no per-row time parsing needed, and the query
// stays portable across the sqlite and postgres drivers.
//
// Before deleting, it checkpoints the newest row about to be removed (see
// chainCheckpoint) so Verify can still validate the hash-chain link into the
// first surviving row after the boundary row itself is gone.
func (a *Auditor) Prune(ctx context.Context, cutoff time.Time) (int64, error) {
	var deleted int64
	sinks := a.durableSinks()
	err := a.chainTransaction(ctx, "prune", 30*time.Second, func(ctx context.Context, tx *sql.Tx) error {
		cutoffStr := cutoff.UTC().Format(time.RFC3339)
		maxID := int64(math.MaxInt64)
		for i := range sinks {
			n, lastID, err := sinks[i].position.undeliveredBeforeTx(ctx, tx, cutoffStr)
			if err != nil {
				return err
			}
			sinks[i].undelivered = n
			if a.keepUndelivered {
				maxID = min(maxID, lastID)
			}
		}
		var err error
		deleted, err = pruneBefore(ctx, tx, cutoffStr, maxID)
		return err
	})
	if err != nil {
		return 0, err
	}
	for _, s := range sinks {
		s.reportUndelivered(a.keepUndelivered)
	}
	return deleted, nil
}

// retentionSink is what a retention sweep needs to know about a durable sink.
type retentionSink struct {
	position deliveryPosition
	events   *prometheus.CounterVec
	// undelivered counts the rows past the cutoff the sink still had to deliver.
	undelivered int64
}

func (a *Auditor) durableSinks() []retentionSink {
	var sinks []retentionSink
	if a.webhook.durable() {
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

// pruneBefore deletes the rows older than cutoffStr whose id is at most maxID
// (math.MaxInt64 when no row must be kept for a sink).
func pruneBefore(ctx context.Context, tx *sql.Tx, cutoffStr string, maxID int64) (int64, error) {
	var boundaryID int64
	var boundaryHash sql.NullString
	err := tx.QueryRowContext(ctx,
		`SELECT id, hash FROM audit_events WHERE ts < ? AND id <= ? ORDER BY id DESC LIMIT 1`,
		cutoffStr, maxID,
	).Scan(&boundaryID, &boundaryHash)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Nothing to prune.
		return 0, nil
	case err != nil:
		return 0, fmt.Errorf("find prune boundary: %w", err)
	}

	// A NULL boundary hash means every row up to the cutoff predates the
	// chain (migration 005 hasn't shipped a hash for anything this old yet);
	// there's no live link to preserve, so skip the checkpoint write.
	//
	// This only ever writes chainConfigKey ("audit.checkpoint"), never
	// headConfigKey ("audit.head") — the two anchors bound the surviving
	// chain from opposite ends and must not clobber each other. Pruning
	// never touches the head even when it deletes the row the head
	// currently points at (a full-table prune): Verify treats a head at or
	// before the checkpoint boundary as already covered by the checkpoint,
	// not as tail truncation (see verifyHead).
	if boundaryHash.Valid && boundaryHash.String != "" {
		cp, mErr := json.Marshal(chainCheckpoint{ID: boundaryID, Hash: boundaryHash.String})
		if mErr != nil {
			return 0, fmt.Errorf("encode audit checkpoint: %w", mErr)
		}
		if err := writeConfigTx(ctx, tx, chainConfigKey, string(cp)); err != nil {
			return 0, fmt.Errorf("write audit checkpoint: %w", err)
		}
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM audit_events WHERE ts < ? AND id <= ?`, cutoffStr, maxID)
	if err != nil {
		return 0, fmt.Errorf("prune audit events: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune audit events: %w", err)
	}
	return n, nil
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

// WriteJSON is a convenience for handlers.
func WriteJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
