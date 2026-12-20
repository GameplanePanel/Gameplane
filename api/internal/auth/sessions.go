package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"reflect"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const (
	sessionCookie = "gameplane_session"
	csrfHeader    = "X-Gameplane-CSRF"
	csrfCookie    = "gameplane_csrf"
	sessionTTL    = 12 * time.Hour
)

var (
	errSessionInvalid = errors.New("session invalid")
	errSessionExpired = errors.New("session expired")
	// ErrCredentialSessionChanged means the account was disabled or the
	// issuing session was invalidated while the request was in flight.
	ErrCredentialSessionChanged = errors.New("credential session changed")
)

type ctxKey int

const userCtxKey ctxKey = iota

// User is the authenticated-user view passed down the middleware
// chain. It's a snapshot, not a live row — mutations require a
// round-trip to the store.
type User struct {
	ID          int64
	Username    string
	DisplayName string
	Email       string
	Role        string

	// Perms is the caller's resolved permission set, three-level map:
	// cluster (outer key; "*" = all clusters) → namespace (middle key;
	// "*" = cluster-wide) → permission set (value; "*" = all permissions).
	// It is loaded from the user's role bindings at authentication time.
	// Nil for Users built outside the session path (treated as holding nothing).
	Perms map[string]map[string]map[string]struct{}

	// sessionEpoch is users.session_epoch as read together with the
	// password hash at login, so the session is bound to that credential.
	sessionEpoch  int64
	browserDigest string
	mcpDigest     string
	suspended     bool
	pendingSetup  bool
}

// SessionStore manages session lifecycle for authenticated users.
type SessionStore struct {
	db               *db.Store
	workloads        scope.WorkloadResolver
	workloadEligible WorkloadEligibility

	// mcpAuditFn records MCP token events; nil until AttachMCPAudit runs.
	mcpAuditFn func(ctx context.Context, method, path, target, reason string, status int) error

	// sftpAuditFn records SFTP refusals; nil until AttachSFTPAudit runs.
	sftpAuditFn func(ctx context.Context, method, path, target, reason string, status int) error
}

// NewSessionStore returns a new SessionStore.
func NewSessionStore(store *db.Store) *SessionStore { return &SessionStore{db: store} }

// sessionDigest returns the hex SHA-256 of a raw session cookie value. The
// sessions table stores only this digest (column "token"), never the cookie
// value, so a copy of the database cannot be replayed as a session cookie.
// The raw value is 256 bits of CSPRNG output, so a plain unsalted hash is
// sufficient and keeps lookup a single equality match.
func sessionDigest(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// FileEditOwner gives the agent an opaque identity for this credential on
// one registration and namespace. An edit ID alone never authorizes resuming
// a different browser or SFTP session's unpublished work.
func FileEditOwner(req *http.Request, registrationUID, namespaceUID string) string {
	ctx := req.Context()
	u := UserFromContext(ctx)
	if _, mcp := MCPTokenFromContext(ctx); mcp || u == nil || u.ID <= 0 || u.mcpDigest != "" || registrationUID == "" || namespaceUID == "" {
		return ""
	}
	digest := u.browserDigest
	caller, sftp := SFTPCallerFromContext(ctx)
	if sftp {
		token, ok := bearerSFTPSession(req)
		if !ok || caller.SessionID <= 0 || digest != "" {
			return ""
		}
		digest = sessionDigest(token)
	}
	if digest == "" {
		return ""
	}
	return sessionDigest(fmt.Sprintf("file-edit\x00%s\x00%s\x00%d\x00%d\x00%d\x00%s",
		registrationUID, namespaceUID, u.ID, u.sessionEpoch, caller.SessionID, digest))
}

// Create writes a new session row for the given user and returns the
// values that need to go back on the response (raw session cookie value +
// CSRF token). Only the digest of the session value is persisted.
func (s *SessionStore) Create(ctx context.Context, userID int64) (session, csrf string, err error) {
	return insertBrowserSession(ctx, s.db.DB, userID, nil)
}

func insertBrowserSession(ctx context.Context, ex db.Execer, userID int64, epoch *int64) (session, csrf string, err error) {
	session = randomToken()
	csrf = randomToken()
	query := `INSERT INTO sessions(token, user_id, csrf_token, expires_at, session_epoch)
		SELECT ?,id,?,?,session_epoch FROM users u WHERE u.id=? AND ` + activeAccountSQL
	args := []any{sessionDigest(session), csrf, time.Now().Add(sessionTTL).UTC().Format(time.RFC3339), userID}
	if epoch != nil {
		query += " AND u.session_epoch=?"
		args = append(args, *epoch)
	}
	result, err := ex.ExecContext(ctx, query, args...)
	if err != nil {
		return "", "", fmt.Errorf("create browser session: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", "", fmt.Errorf("check browser sign-in: %w", err)
	}
	if n != 1 {
		return "", "", errSessionInvalid
	}
	return session, csrf, nil
}

// createAtEpoch issues a local or SSO browser session bound to the epoch seen
// at authentication. The recorded sign-in survives expiry and logout.
func (s *SessionStore) createAtEpoch(ctx context.Context, userID, epoch int64, checks ...signInCheck) (session, csrf string, err error) {
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return "", "", fmt.Errorf("begin browser sign-in: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, check := range checks {
		if err := check(ctx, tx); err != nil {
			return "", "", fmt.Errorf("verify sign-in policy: %w", err)
		}
	}
	signedIn := db.NowTimestamp()
	if _, err := tx.ExecContext(ctx,
		`UPDATE users SET last_sign_in_at = ? WHERE id = ? AND session_epoch = ? AND suspended = 0
		 AND (last_sign_in_at IS NULL OR last_sign_in_at < ?)`,
		signedIn, userID, epoch, signedIn); err != nil {
		return "", "", fmt.Errorf("record browser sign-in: %w", err)
	}
	session, csrf, err = insertBrowserSession(ctx, tx, userID, &epoch)
	if err != nil {
		return "", "", fmt.Errorf("authorize browser session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", "", fmt.Errorf("commit browser sign-in: %w", err)
	}
	return session, csrf, nil
}

// StartGC launches a background goroutine that deletes expired session
// rows on the given interval until ctx is cancelled. Without this,
// expired sessions only get cleaned on the unlikely event that their
// exact token is re-looked-up — the table grows forever in practice.
func (s *SessionStore) StartGC(ctx context.Context, interval time.Duration) {
	go s.RunGC(ctx, interval)
}

// RunGC sweeps expired sessions and fully refilled PostgreSQL rate buckets until cancelled.
func (s *SessionStore) RunGC(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Hour
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.gcOnce(ctx)
			if s.db.Driver == "postgres" {
				if _, err := s.db.DB.ExecContext(ctx, `DELETE FROM api_rate_buckets WHERE next_us < floor(extract(epoch FROM statement_timestamp())*1000000)::bigint`); err != nil && ctx.Err() == nil {
					slog.Warn("rate limit gc", "err", err)
				}
				if _, err := s.db.DB.ExecContext(ctx, `DELETE FROM notification_claims WHERE claimed_at < CURRENT_TIMESTAMP - INTERVAL '7 days'`); err != nil && ctx.Err() == nil {
					slog.Warn("notification claim gc", "err", err)
				}
			}
		}
	}
}

// DeleteForUser drops every session row owned by the given user. Call it
// after a security event (password reset, account disable, sign-off) so
// active sessions can't continue. A role or binding change does not call
// it: permissions are resolved on every request instead.
func (s *SessionStore) DeleteForUser(ctx context.Context, userID int64) error {
	return s.DeleteForUserWith(ctx, s.db.DB, userID)
}

// DeleteForUserWith deletes browser sessions, revokes SFTP sessions and
// marks any MCP tokens invalidated by a changed account epoch as revoked.
func (s *SessionStore) DeleteForUserWith(ctx context.Context, ex db.Execer, userID int64) error {
	if _, err := ex.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
		return fmt.Errorf("delete browser sessions: %w", err)
	}
	if _, err := ex.ExecContext(ctx, `UPDATE mcp_tokens SET revoked_at=? WHERE user_id=? AND revoked_at IS NULL
		AND session_epoch<>(SELECT session_epoch FROM users WHERE id=?)`, time.Now().UTC().Format(time.RFC3339), userID, userID); err != nil {
		return fmt.Errorf("revoke invalidated MCP tokens: %w", err)
	}
	if err := s.RevokeSFTPSessions(ctx, ex, userID, ""); err != nil {
		return fmt.Errorf("delete sessions: sftp: %w", err)
	}
	return nil
}

func (s *SessionStore) gcOnce(ctx context.Context) {
	now := time.Now().UTC()
	cutoff := now.Format(time.RFC3339)
	res, err := s.db.DB.ExecContext(ctx,
		`DELETE FROM sessions WHERE expires_at < ?`, cutoff)
	if err != nil {
		slog.Warn("session gc", "err", err)
		return
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		slog.Info("session gc", "deleted", n)
	}
	// MCP tokens: drop expired rows, and revoked rows once they have been
	// kept for the 30-day list window.
	mcpCutoff := now.Add(-mcpRevokedKeep).Format(time.RFC3339)
	if _, err := s.db.DB.ExecContext(ctx,
		`DELETE FROM mcp_tokens WHERE expires_at < ? OR revoked_at < ?`, mcpCutoff, mcpCutoff); err != nil {
		slog.Warn("mcp token gc", "err", err)
	}
	// SFTP sessions: drop rows an hour after they expired or were revoked (the 30 s session check
	// treats a missing row as revoked). Revoked service tokens are kept 30 days like MCP tokens.
	sftpCutoff := now.Add(-time.Hour).Format(time.RFC3339)
	if _, err := s.db.DB.ExecContext(ctx, `DELETE FROM sftp_sessions WHERE expires_at < ? OR revoked_at < ?`, sftpCutoff, sftpCutoff); err != nil {
		slog.Warn("sftp session gc", "err", err)
	}
	if _, err := s.db.DB.ExecContext(ctx, `DELETE FROM sftp_service_tokens WHERE revoked_at < ?`, mcpCutoff); err != nil {
		slog.Warn("sftp service token gc", "err", err)
	}
}

// Authenticate is the middleware wrapping all protected routes.
func (s *SessionStore) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		cookie, err := req.Cookie(sessionCookie)
		if err != nil {
			// No session cookie: a bearer MCP token may authenticate instead.
			// A request with a cookie never looks at the Authorization header.
			if raw, ok := bearerMCPToken(req); ok {
				s.serveMCPToken(w, req, raw, next)
				return
			}
			if raw, ok := bearerSFTPSession(req); ok {
				s.serveSFTPSession(w, req, raw, next)
				return
			}
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		u, csrf, err := s.lookup(req.Context(), cookie.Value)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errSessionInvalid) || errors.Is(err, errSessionExpired) {
				httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			} else {
				// Store failures deny access but do not imply logout. Never put
				// database, account, cookie or permission details in the response.
				httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
			}
			return
		}
		if isMutating(req.Method) {
			if req.Header.Get(csrfHeader) != csrf {
				httperr.WriteMessage(w, req, messages.New("server.auth.csrf_mismatch", nil))
				return
			}
		}
		ctx := context.WithValue(req.Context(), userCtxKey, u)
		// Record the actor on any audit holder the outer audit middleware
		// installed, so the audit log attributes this request to the user
		// (the user ctx below doesn't propagate back up to that middleware).
		SetActor(req.Context(), u.Username)
		next.ServeHTTP(w, req.WithContext(ctx))
	})
}

type streamSessionKey struct{}

type streamSessionCheck struct {
	recheck func(context.Context) bool
	bound   bool
}
type streamPolicyKey struct{}
type streamCredentialKey struct{}
type streamTickKey struct{}

// WithStreamPolicy records which authority the route rechecks. A resource
// binding supplies its own live grant validator and passes an empty panel key.
// An unbound panel operation supplies its exact primary permission instead.
func WithStreamPolicy(ctx context.Context, panelPermission string) context.Context {
	return context.WithValue(ctx, streamPolicyKey{}, panelPermission)
}

// StreamTick is true only during an open stream's periodic grant check.
// Admission, handoff and mutation checks still use the full resolver.
func StreamTick(ctx context.Context) bool {
	tick, _ := ctx.Value(streamTickKey{}).(bool)
	return tick
}

// RevalidateStreamSession checks the original credential again at stream
// handoff, after potentially slow upstream setup. The binding is checked
// separately. A handler outside the stream middleware has no extra check.
func RevalidateStreamSession(ctx context.Context) bool {
	check, _ := ctx.Value(streamSessionKey{}).(streamSessionCheck)
	return ctx.Err() == nil && (check.recheck == nil || check.recheck(ctx))
}

// RevalidateBoundStreamSession requires both a live credential and an
// operation bound before the stream validator was installed. A stream
// mounted without either middleware cannot safely wait for periodic checks.
func RevalidateBoundStreamSession(ctx context.Context) bool {
	check, _ := ctx.Value(streamSessionKey{}).(streamSessionCheck)
	return check.bound && check.recheck != nil && ctx.Err() == nil && check.recheck(ctx)
}

// RevalidateStreams bounds how long a stream can outlive its session, SQL
// permissions, or a resource grant bound by the preceding RBAC middleware.
func (s *SessionStore) RevalidateStreams(isStream func(*http.Request) bool, interval time.Duration, grantValid func(context.Context, int64) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !isStream(req) {
				next.ServeHTTP(w, req)
				return
			}
			initial := UserFromContext(req.Context())
			panelPermission, scoped := req.Context().Value(streamPolicyKey{}).(string)
			recheck, ok := s.streamRecheck(req)
			if !ok || initial == nil {
				httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
				return
			}
			sessionValid := func(ctx context.Context) bool {
				check, stop := context.WithTimeout(ctx, interval)
				defer stop()
				if scoped {
					// The resource validator loads the target's grants. Looking up
					// every other registration here also couples their availability.
					check = context.WithValue(check, streamCredentialKey{}, true)
				}
				active, found := recheck(check)
				if !found || active == nil || active.ID != initial.ID || check.Err() != nil {
					return false
				}
				if !scoped {
					// Older callers without an exact grant binding must still fail
					// closed if their original SQL authority changes.
					return active.Role == initial.Role && reflect.DeepEqual(active.Perms, initial.Perms)
				}
				if initial.IsPrimaryAdmin() && !active.IsPrimaryAdmin() {
					return false
				}
				return panelPermission == "" || active.Can(panelPermission, false, "", "")
			}
			validation := streamSessionCheck{recheck: sessionValid, bound: scoped && grantValid != nil}
			ctx, cancel := context.WithCancel(context.WithValue(req.Context(), streamSessionKey{}, validation))
			defer cancel()
			go func() {
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						check, stop := context.WithTimeout(ctx, interval)
						// A stalled checker must not keep the stream alive past its deadline.
						stopCancel := context.AfterFunc(check, cancel)
						tick := context.WithValue(check, streamTickKey{}, true)
						valid := sessionValid(check) && grantValid != nil && grantValid(tick, initial.ID) && check.Err() == nil
						stopCancel()
						stop()
						if !valid {
							cancel()
							return
						}
					}
				}
			}()
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	}
}

// streamRecheck repeats the lookup of the original browser cookie, MCP
// token or SFTP session token for as long as the stream remains open.
// SFTP requests carry no cookie, so their transfers are re-checked against the SFTP session row, which
// revocation, expiry and the owner's session epoch all reach. ok is false when the request carries
// neither credential.
func (s *SessionStore) streamRecheck(req *http.Request) (func(context.Context) (*User, bool), bool) {
	if id, isMCP := MCPTokenFromContext(req.Context()); isMCP {
		raw, ok := bearerMCPToken(req)
		if !ok {
			return nil, false
		}
		return func(ctx context.Context) (*User, bool) {
			u, current, err := s.lookupMCPToken(ctx, raw)
			return u, err == nil && current == id
		}, true
	}
	if caller, isSFTP := SFTPCallerFromContext(req.Context()); isSFTP && caller.SessionID != 0 {
		raw, ok := bearerSFTPSession(req)
		if !ok {
			return nil, false
		}
		sessionID := caller.SessionID
		return func(ctx context.Context) (*User, bool) {
			u, sess, err := s.LookupSFTPSessionToken(ctx, raw)
			if err != nil || sess.ID != sessionID {
				return nil, false
			}
			// A running transfer is use of the session: slide it (at most once a minute), so a
			// long upload or download is not cut when the 15-minute lifetime runs out mid-stream.
			s.slideSFTPSession(ctx, sessionID)
			return u, true
		}, true
	}
	cookie, err := req.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	return func(ctx context.Context) (*User, bool) {
		u, _, err := s.lookup(ctx, cookie.Value)
		return u, err == nil
	}, true
}

func (s *SessionStore) lookup(ctx context.Context, token string) (*User, string, error) {
	digest := sessionDigest(token)
	var (
		u       User
		csrf    string
		expires string
	)
	err := s.db.DB.QueryRowContext(ctx, `
		SELECT u.id, u.username, COALESCE(u.display_name,''), COALESCE(u.email,''), u.role, s.csrf_token, s.expires_at, s.session_epoch
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token = ? AND s.session_epoch = u.session_epoch AND `+activeAccountSQL, digest,
	).Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &csrf, &expires, &u.sessionEpoch)
	if err != nil {
		return nil, "", err
	}
	exp, perr := time.Parse(time.RFC3339, expires)
	if perr != nil {
		// A corrupt expires_at row is indistinguishable from an expired
		// session from the client's perspective — delete it and make the
		// user log in again. Log so it's visible in ops.
		slog.Warn("session expires_at parse", "err", perr, "value", expires)
		_, _ = s.db.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, digest)
		return nil, "", errSessionInvalid
	}
	if !time.Now().Before(exp) {
		_, _ = s.db.DB.ExecContext(ctx, `DELETE FROM sessions WHERE token = ?`, digest)
		return nil, "", errSessionExpired
	}
	perms, perr := s.LoadPerms(ctx, u.ID)
	if perr != nil {
		return nil, "", perr
	}
	u.Perms = perms
	u.browserDigest = digest
	return &u, csrf, nil
}

// HandleLogout deletes the current session cookie server-side.
func (s *SessionStore) HandleLogout() http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if c, err := req.Cookie(sessionCookie); err == nil {
			if _, err := s.db.DB.ExecContext(req.Context(), `DELETE FROM sessions WHERE token = ?`, sessionDigest(c.Value)); err != nil {
				httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
				return
			}
		}
		clearCookie(w, sessionCookie)
		// The CSRF cookie is JS-readable while set (see setCSRFCookie), but
		// clearing it is server-driven and browsers match a delete on
		// Name/Domain/Path — the HttpOnly flag on the clearing Set-Cookie
		// doesn't matter, so clearCookie always sends HttpOnly.
		clearCookie(w, csrfCookie)
		w.WriteHeader(http.StatusNoContent)
	}
}

// UserFromContext returns the authenticated user from a context, or nil.
func UserFromContext(ctx context.Context) *User {
	u, _ := ctx.Value(userCtxKey).(*User)
	return u
}

// WithUser returns a context carrying u as the authenticated caller.
// The handler middleware sets this in production; tests use it directly
// to bypass the cookie/session round-trip.
func WithUser(ctx context.Context, u *User) context.Context {
	return context.WithValue(ctx, userCtxKey, u)
}

func isMutating(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing means the OS CSPRNG is broken — there is
		// no safe continuation for an auth system. Panicking fails the
		// request loudly rather than handing out an all-zero token.
		panic("crypto/rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func setSessionCookie(w http.ResponseWriter, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(ttl),
	})
}

func setCSRFCookie(w http.ResponseWriter, token string, ttl time.Duration) {
	// CSRF cookie is deliberately NOT HttpOnly so the SPA can read it
	// and echo it back as the X-Gameplane-CSRF header.
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookie,
		Value:    token,
		Path:     "/",
		Secure:   true,
		HttpOnly: false,
		SameSite: http.SameSiteLaxMode,
		Expires:  time.Now().Add(ttl),
	})
}

func clearCookie(w http.ResponseWriter, name string) {
	clearCookieAt(w, name, "/")
}

// clearCookieAt clears a cookie set on a specific path — browsers only
// drop a cookie when the clearing Set-Cookie carries the same Path.
//
// HttpOnly is always set here regardless of how the cookie was originally
// created: a deletion (Value: "", MaxAge: -1) is matched by the browser on
// Name/Domain/Path only, so the HttpOnly flag has no bearing on whether the
// clear lands, including for the JS-readable CSRF cookie.
func clearCookieAt(w http.ResponseWriter, name string, path string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: "", Path: path, MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}
