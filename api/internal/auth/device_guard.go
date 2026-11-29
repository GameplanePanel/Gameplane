package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// DeviceTokenFailLimiter caps failed device bearer-token lookups per client IP. It is
// checked only after a failed lookup, so valid tokens are never throttled by it.
var DeviceTokenFailLimiter = namedBucket("device_token_fail_ip", 5.0/60.0, 10)

// DeviceRequestLimiter caps requests per device, keyed by device ID. It is checked on
// every device-authenticated request.
var DeviceRequestLimiter = namedBucket("device_request", 5.0, 50)

// AttachDeviceAudit installs the audit writer for device events (sign-in, sign-out,
// rename, revoke and guard refusals). It is called once at startup, after the auditor
// exists (auth cannot import audit).
func (s *SessionStore) AttachDeviceAudit(fn func(ctx context.Context, method, path, target, reason string, status int) error) {
	s.deviceAuditFn = fn
}

// AuditDevice records a device event through the attached writer. The row's actor is the
// user on ctx and its source is "app" when ctx carries a device caller (see WithDevice).
// It is a no-op when no writer is attached; a failed write is logged and ignored.
func (s *SessionStore) AuditDevice(ctx context.Context, req *http.Request, target, reason string, status int) {
	if s.deviceAuditFn == nil {
		return
	}
	if err := s.deviceAuditFn(context.WithoutCancel(ctx), req.Method, req.URL.Path, target, reason, status); err != nil {
		slog.Warn("device audit", "reason", reason, "err", err)
	}
}

// bearerDeviceToken returns the device token in an "Authorization: Bearer" header, if it has the device prefix.
func bearerDeviceToken(req *http.Request) (string, bool) {
	return bearerWithPrefix(req, DeviceTokenPrefix)
}

// serveDeviceToken authenticates a bearer device token and serves the request with the
// token owner as the user. No cookie and no CSRF token are involved. Failures never
// reveal which check failed.
func (s *SessionStore) serveDeviceToken(w http.ResponseWriter, req *http.Request, raw string, next http.Handler) {
	u, caller, err := s.lookupDevice(req.Context(), raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// Limit first so a flood of bad tokens cannot write unbounded audit rows.
			if !DeviceTokenFailLimiter.Allow(mcpClientIP(req)) {
				httperr.WriteMessage(w, req, messages.New("server.common.too_many_requests", nil))
				return
			}
			s.AuditDevice(req.Context(), req, "", "device-refused", http.StatusUnauthorized)
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
		return
	}
	if !DeviceRequestLimiter.Allow(fmt.Sprint(caller.ID)) {
		httperr.WriteMessage(w, req, messages.New("server.common.too_many_requests", nil))
		return
	}
	ctx := WithUser(req.Context(), u)
	ctx = WithDevice(ctx, caller)
	SetActor(req.Context(), u.Username)
	SetSource(req.Context(), DeviceAuditSource)
	s.touchDevice(ctx, caller.ID)
	next.ServeHTTP(w, req.WithContext(ctx))
}

// deviceRoutes are the routes a device token may call (contracts/rest-api.md, "Device
// guard"). Every pattern is anchored and names are matched as [^/:]+. method "" matches
// any method. The guard only narrows: RBAC still decides each allowed route as for a session.
var deviceRoutes = []struct {
	method string
	re     *regexp.Regexp
}{
	// Read.
	{http.MethodGet, regexp.MustCompile(`^/fleet/(servers|backups)$`)},
	{http.MethodGet, regexp.MustCompile(`^/servers$`)},
	{http.MethodGet, regexp.MustCompile(`^/servers/[^/:]+$`)},
	{http.MethodGet, regexp.MustCompile(`^/servers/[^/:]+/(capabilities|access|events)$`)},
	{http.MethodGet, regexp.MustCompile(`^/events$`)},
	{http.MethodGet, regexp.MustCompile(`^/backups$`)},
	{http.MethodGet, regexp.MustCompile(`^/servers/[^/:]+/players(/banned|/operators)?$`)},
	{http.MethodGet, regexp.MustCompile(`^/users/me$`)},
	{http.MethodGet, regexp.MustCompile(`^/users/me/preferences$`)},
	{http.MethodGet, regexp.MustCompile(`^/admin/installation$`)},
	// Act.
	{http.MethodPost, regexp.MustCompile(`^/servers/[^/:]+:(start|stop|restart)$`)},
	{http.MethodPost, regexp.MustCompile(`^/servers/[^/:]+/players/(kick|ban)$`)},
	{http.MethodPost, regexp.MustCompile(`^/backups$`)},
	// Live (the token travels in the Authorization header of the upgrade request).
	{http.MethodGet, regexp.MustCompile(`^/ws/servers/[^/:]+/(console|logs|logs/pod)$`)},
	// Own.
	{"", regexp.MustCompile(`^/mobile/v1/[A-Za-z0-9/_-]+$`)},
	{http.MethodGet, regexp.MustCompile(`^/users/me/devices$`)},
	{http.MethodDelete, regexp.MustCompile(`^/auth/device$`)},
}

// deviceRouteAllowed reports whether a device token may call method on path.
func deviceRouteAllowed(method, path string) bool {
	if strings.Contains(path, "..") {
		return false
	}
	for _, r := range deviceRoutes {
		if (r.method == "" || r.method == method) && r.re.MatchString(path) {
			return true
		}
	}
	return false
}

// DeviceGuard limits device-token requests to deviceRoutes; anything else is refused with
// server.devices.route_not_allowed. Requests without a device caller pass through unchanged.
func (s *SessionStore) DeviceGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, ok := DeviceFromContext(req.Context()); !ok {
			next.ServeHTTP(w, req)
			return
		}
		if !deviceRouteAllowed(req.Method, req.URL.Path) {
			s.AuditDevice(req.Context(), req, "", "device-refused", http.StatusForbidden)
			httperr.WriteMessage(w, req, messages.New("server.devices.route_not_allowed", nil))
			return
		}
		next.ServeHTTP(w, req)
	})
}

// DeviceStream narrows isStream to requests made with a device token, for
// RevalidateStreams on panels that do not re-check every stream.
func DeviceStream(isStream func(*http.Request) bool) func(*http.Request) bool {
	return func(req *http.Request) bool {
		_, ok := DeviceFromContext(req.Context())
		return ok && isStream(req)
	}
}
