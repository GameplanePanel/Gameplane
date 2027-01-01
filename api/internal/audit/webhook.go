package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/netguard"
)

// webhookEvents counts audit-event webhook deliveries by outcome. A "dropped",
// "failed" or "rejected" delta is operationally important — it means the
// external audit mirror has a gap — so it's surfaced at /metrics (default
// registry, served by promhttp).
var webhookEvents = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "gameplane_audit_webhook_events_total",
	Help: "Audit-event webhook deliveries by result (sent, failed, rejected, dropped, retained).",
}, []string{"result"})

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
	// current, when set, names the receiver instead of url and auth
	// (NewFollowingWebhookSink).
	current func() WebhookTarget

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
// every event is sent to it. The syslog bridge add-on is the only
// receiver that skips this call: its sink connects over mTLS (UseTransport).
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
	target := s.target()
	if target.URL == "" {
		return deliveryRetry
	}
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
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target.URL, bytes.NewReader(body))
	if err != nil {
		webhookEvents.WithLabelValues("failed").Inc()
		slog.Warn("audit webhook build request failed", "err", err)
		return deliveryRetry
	}
	req.Header.Set("Content-Type", "application/json")
	if hash != "" {
		req.Header.Set("Idempotency-Key", hash)
	}
	if target.Auth != "" {
		req.Header.Set("Authorization", target.Auth)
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
