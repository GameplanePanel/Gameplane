package audit

import (
	"bufio"
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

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
			ctx = withAttribution(ctx)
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

// Unwrap lets a response controller interrupt a blocked export write.
func (r *responseRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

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
