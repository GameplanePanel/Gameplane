package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

// bearerMCPToken returns the MCP token in an "Authorization: Bearer" header, if it has the MCP prefix.
func bearerMCPToken(req *http.Request) (string, bool) {
	h := req.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return "", false
	}
	tok := strings.TrimPrefix(h, "Bearer ")
	if !strings.HasPrefix(tok, MCPTokenPrefix) {
		return "", false
	}
	return tok, true
}

// mcpClientIP returns the client IP the same way the rate limiter does.
func mcpClientIP(req *http.Request) string {
	if ip := middleware.GetClientIP(req.Context()); ip != "" {
		return LimiterSourceKey(ip)
	}
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return LimiterSourceKey(req.RemoteAddr)
	}
	return LimiterSourceKey(host)
}

// serveMCPToken authenticates a bearer MCP token and serves the request
// with the token owner as the user. Failures never reveal which check failed.
func (s *SessionStore) serveMCPToken(w http.ResponseWriter, req *http.Request, raw string, next http.Handler) {
	u, id, err := s.lookupMCPToken(req.Context(), raw)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errSessionInvalid) || errors.Is(err, errSessionExpired) {
			// Limit first so a flood of bad tokens cannot write unbounded audit rows.
			if !MCPTokenFailLimiter.Allow(mcpClientIP(req)) {
				httperr.WriteMessage(w, req, messages.New("server.common.too_many_requests", nil))
				return
			}
			s.mcpAudit(req.Context(), req, "mcp-refused", http.StatusUnauthorized)
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
		return
	}
	if !MCPTokenReadLimiter.Allow(fmt.Sprint(id)) {
		httperr.WriteMessage(w, req, messages.New("server.common.too_many_requests", nil))
		return
	}
	ctx := context.WithValue(req.Context(), userCtxKey, u)
	ctx = WithMCPToken(ctx, id)
	SetActor(req.Context(), u.Username+" (mcp)")
	s.touchMCPToken(ctx, id)
	next.ServeHTTP(w, req.WithContext(ctx))
}

// MCPTokenRoutes are the anchored path patterns a token may call. Every
// route is GET or HEAD only. Names are matched as [^/:]+.
var MCPTokenRoutes = []string{
	`^/users/me$`,
	`^/clusters$`,
	`^/namespaces$`,
	`^/servers$`,
	`^/servers/[^/:]+$`,
	`^/servers/[^/:]+/(events|pods)$`,
	`^/servers/[^/:]+/logs/pod/tail$`,
	`^/(templates|backups|schedules|restores)$`,
	`^/(templates|backups|schedules|restores)/[^/:]+$`,
	`^/modules$`,
	`^/modules/sources$`,
	`^/modules/[^/:]+$`,
	`^/users/me/servers$`,
	`^/pods$`,
	`^/pods/[^/:]+$`,
	`^/kube-events$`,
	`^/admin/system-logs/(api|operator)$`,
	// Panel-only MCP tools (mcp-server internal/panel/views.go): reads with
	// no Kubernetes equivalent. Server files and the modpack read (both can
	// write on GET), downloads, streams and credential routes stay off this list.
	`^/servers/[^/:]+/(status|capabilities|access|template|mods)$`,
	`^/servers/[^/:]+/mods/updates$`,
	`^/servers/[^/:]+/players(/(banned|operators|whitelist))?$`,
	`^/servers/[^/:]+/logs/(pod/)?history$`,
	`^/servers/[^/:]+:captures$`,
	`^/cluster(/(info|stats))?$`,
	`^/fleet/(inventory|placements)$`,
	`^/backup-destinations$`,
	`^/backup-destinations/[^/:]+$`,
	`^/dns/zones$`,
	`^/dns/zones/[^/:]+(/records)?$`,
	`^/admin/audit(/verify)?$`,
	`^/admin/installation$`,
	`^/roles(/permissions)?$`,
	`^/users$`,
	`^/users/[^/:]+/bindings$`,
}

// mcpTokenExcluded lists paths that match a pattern above but are not
// readable by tokens. /modules/catalog matches ^/modules/[^/:]+$ and is refused here.
var mcpTokenExcluded = regexp.MustCompile(`^/modules/catalog$`)

var mcpTokenRouteRes = func() []*regexp.Regexp {
	out := make([]*regexp.Regexp, 0, len(MCPTokenRoutes))
	for _, p := range MCPTokenRoutes {
		out = append(out, regexp.MustCompile(p))
	}
	return out
}()

func mcpTokenRouteAllowed(path string) bool {
	if mcpTokenExcluded.MatchString(path) {
		return false
	}
	for _, re := range mcpTokenRouteRes {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

// MCPReadRoute applies the token route allowlist to a projected prerequisite
// or access preview. The regular request guard also checks the HTTP method.
func MCPReadRoute(path string) bool { return mcpTokenRouteAllowed(path) }

// statusRecorder captures the status code written by the wrapped handler.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Flush forwards to the wrapped writer so streaming handlers (system logs)
// that assert http.Flusher keep working behind the guard.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		if r.status == 0 {
			r.status = http.StatusOK
		}
		f.Flush()
	}
}

// firstMCPSession reports whether this token and session ID have not been
// seen in the last 24 hours, and records the sighting. Expired entries are
// pruned on insert; a token past maxMCPSessionsPerToken records no more.
func firstMCPSession(tokenID int64, session string, now time.Time) bool {
	tokenPrefix := fmt.Sprintf("%d/", tokenID)
	key := tokenPrefix + session
	mcpSessions.mu.Lock()
	defer mcpSessions.mu.Unlock()
	if seen, ok := mcpSessions.seen[key]; ok && now.Sub(seen) < mcpSessionTTL {
		return false
	}
	perToken := 0
	for k, t := range mcpSessions.seen {
		if now.Sub(t) >= mcpSessionTTL {
			delete(mcpSessions.seen, k)
			continue
		}
		if strings.HasPrefix(k, tokenPrefix) {
			perToken++
		}
	}
	if perToken >= maxMCPSessionsPerToken {
		return false
	}
	mcpSessions.seen[key] = now
	return true
}

// MCPTokenGuard limits token-authenticated requests to read-only routes in
// MCPTokenRoutes. Requests without a token pass through unchanged.
func (s *SessionStore) MCPTokenGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		id, ok := MCPTokenFromContext(req.Context())
		if !ok {
			next.ServeHTTP(w, req)
			return
		}
		ctx := req.Context()
		if (req.Method != http.MethodGet && req.Method != http.MethodHead) ||
			len(req.Header.Values("Upgrade")) != 0 || !mcpTokenRouteAllowed(req.URL.Path) {
			s.mcpAudit(ctx, req, "mcp-refused", http.StatusForbidden)
			httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
			return
		}

		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, req)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			s.mcpAudit(ctx, req, "mcp-refused", status)
		}
		if sess := req.Header.Get(mcpSessionHeader); mcpSessionIDRe.MatchString(sess) {
			if firstMCPSession(id, sess, time.Now()) {
				s.mcpAudit(ctx, req, "mcp-session", status)
			}
		}
	})
}
