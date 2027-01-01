package auth

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// MCPTokenPrefix starts every personal MCP token, so the bearer path can tell
// a token from any other credential without a lookup.
const MCPTokenPrefix = "gpmcp_"

const (
	mcpTokenRandomBytes = 32
	mcpTokenBodyLen     = 43 // base64 raw URL encoding of 32 bytes
	maxMCPTokenNameLen  = 64
	maxActiveMCPTokens  = 10
	mcpRevokedKeep      = 30 * 24 * time.Hour
	mcpSessionTTL       = 24 * time.Hour
	mcpSessionHeader    = "X-Gameplane-MCP-Session"
	lastUsedInterval    = time.Minute
)

// mcpTokenLifetimes are the allowed expiry windows in days.
var mcpTokenLifetimes = []int{7, 30, 90, 365}

// MCPToken is the listed view of a token. The secret is never part of it.
type MCPToken struct {
	ID         int64      `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"createdAt"`
	ExpiresAt  time.Time  `json:"expiresAt"`
	LastUsedAt *time.Time `json:"lastUsedAt"`
	RevokedAt  *time.Time `json:"revokedAt"`
}

// Errors returned by the MCP token store. Handlers map them to responses.
var (
	ErrMCPTokenName      = errors.New("mcp token: name must be 1 to 64 characters")
	ErrMCPTokenLifetime  = errors.New("mcp token: lifetime must be 7, 30, 90 or 365 days")
	ErrMCPTokenDuplicate = errors.New("mcp token: name already in use")
	ErrMCPTokenLimit     = errors.New("mcp token: too many active tokens")
	ErrMCPTokenNotFound  = errors.New("mcp token: not found")
)

// mcpTokenKey is the context key for the token ID of a token-authenticated request.
type mcpTokenKey struct{}

// WithMCPToken returns a context carrying the ID of the MCP token that authenticated the request.
func WithMCPToken(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, mcpTokenKey{}, id)
}

// MCPTokenFromContext returns the MCP token ID that authenticated the request, if any.
func MCPTokenFromContext(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(mcpTokenKey{}).(int64)
	return id, ok
}

// mcpLastTouch records the last last_used_at write per token ID.
var mcpLastTouch sync.Map

// mcpSessionIDRe bounds the session IDs the guard records. The MCP server
// sends 16 random bytes as unpadded base64url (22 characters); other values
// are not audited as sessions.
var mcpSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// maxMCPSessionsPerToken caps the session IDs recorded per token within
// mcpSessionTTL, so a client that sends a fresh ID on every request cannot
// flood the audit log or grow the sighting map without bound.
const maxMCPSessionsPerToken = 20

// mcpSessions records first sightings of X-Gameplane-MCP-Session values, keyed tokenID+"/"+session.
var mcpSessions = struct {
	mu   sync.Mutex
	seen map[string]time.Time
}{seen: map[string]time.Time{}}

// AttachMCPAudit installs the audit writer for MCP events. It is called once
// at startup, after the auditor exists (auth cannot import audit).
func (s *SessionStore) AttachMCPAudit(fn func(ctx context.Context, method, path, target, reason string, status int) error) {
	s.mcpAuditFn = fn
}

// mcpAudit records an MCP event through the attached writer. It is a no-op when none is attached.
func (s *SessionStore) mcpAudit(ctx context.Context, req *http.Request, reason string, status int) {
	if s.mcpAuditFn == nil {
		return
	}
	if err := s.mcpAuditFn(context.WithoutCancel(ctx), req.Method, req.URL.Path, "", reason, status); err != nil {
		slog.Warn("mcp audit", "reason", reason, "err", err)
	}
}

// newMCPTokenID returns a random positive 53-bit integer for mcp_tokens.id.
// maxSafeJSONInt is 2^53-1, the largest integer a JSON number carries exactly.
const maxSafeJSONInt = 1<<53 - 1

func newMCPTokenID() int64 {
	for {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			panic("crypto/rand: " + err.Error())
		}
		// 53 bits: the id travels as a JSON number, and JavaScript (the
		// dashboard) loses precision above Number.MAX_SAFE_INTEGER.
		if id := int64(binary.BigEndian.Uint64(b[:]) & maxSafeJSONInt); id != 0 {
			return id
		}
	}
}

func validMCPTokenName(name string) (string, error) {
	name = strings.TrimSpace(name)
	n := utf8.RuneCountInString(name)
	if n < 1 || n > maxMCPTokenNameLen {
		return "", ErrMCPTokenName
	}
	return name, nil
}

func validMCPTokenLifetime(days int) error {
	for _, d := range mcpTokenLifetimes {
		if d == days {
			return nil
		}
	}
	return ErrMCPTokenLifetime
}

// CreateMCPToken creates a named token for userID that expires after days.
// It returns the token string, which is shown once and never stored.
func (s *SessionStore) CreateMCPToken(ctx context.Context, userID int64, name string, days int) (MCPToken, string, error) {
	name, err := validMCPTokenName(name)
	if err != nil {
		return MCPToken{}, "", err
	}
	if err := validMCPTokenLifetime(days); err != nil {
		return MCPToken{}, "", err
	}

	raw := make([]byte, mcpTokenRandomBytes)
	if _, err := rand.Read(raw); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	token := MCPTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)

	now := time.Now().UTC()
	expires := now.Add(time.Duration(days) * 24 * time.Hour)
	tok := MCPToken{
		ID:        newMCPTokenID(),
		Name:      name,
		Prefix:    token[:10],
		CreatedAt: now.Truncate(time.Second),
		ExpiresAt: expires.Truncate(time.Second),
	}

	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return MCPToken{}, "", fmt.Errorf("begin mcp token tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	epoch, err := credentialEpoch(ctx, tx, userID)
	if err != nil {
		return MCPToken{}, "", fmt.Errorf("authorize mcp token: %w", err)
	}
	var active int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM mcp_tokens WHERE user_id = ? AND session_epoch = ? AND revoked_at IS NULL AND expires_at > ?`,
		userID, epoch, now.Format(time.RFC3339),
	).Scan(&active); err != nil {
		return MCPToken{}, "", fmt.Errorf("count mcp tokens: %w", err)
	}
	if active >= maxActiveMCPTokens {
		return MCPToken{}, "", ErrMCPTokenLimit
	}

	var one int
	err = tx.QueryRowContext(ctx,
		`SELECT 1 FROM mcp_tokens WHERE user_id = ? AND session_epoch = ? AND name = ? AND revoked_at IS NULL AND expires_at > ?`,
		userID, epoch, name, now.Format(time.RFC3339),
	).Scan(&one)
	switch {
	case err == nil:
		return MCPToken{}, "", ErrMCPTokenDuplicate
	case !errors.Is(err, sql.ErrNoRows):
		return MCPToken{}, "", fmt.Errorf("check mcp token name: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO mcp_tokens(id, user_id, name, digest, prefix, session_epoch, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		tok.ID, userID, name, sessionDigest(token), tok.Prefix, epoch,
		now.Format(time.RFC3339), expires.Format(time.RFC3339),
	); err != nil {
		return MCPToken{}, "", fmt.Errorf("insert mcp token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return MCPToken{}, "", fmt.Errorf("commit mcp token: %w", err)
	}
	return tok, token, nil
}

// ListMCPTokens returns userID's tokens, newest first. Tokens revoked or
// expired more than 30 days ago are hidden.
func (s *SessionStore) ListMCPTokens(ctx context.Context, userID int64) ([]MCPToken, error) {
	cutoff := time.Now().UTC().Add(-mcpRevokedKeep).Format(time.RFC3339)
	rows, err := s.db.DB.QueryContext(ctx, `
		SELECT id, name, prefix, created_at, expires_at, last_used_at, revoked_at
		FROM mcp_tokens
		WHERE user_id = ? AND expires_at >= ? AND (revoked_at IS NULL OR revoked_at >= ?)
		  AND (revoked_at IS NOT NULL OR session_epoch=(SELECT session_epoch FROM users WHERE id=?))
		ORDER BY created_at DESC, id DESC`, userID, cutoff, cutoff, userID)
	if err != nil {
		return nil, fmt.Errorf("list mcp tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := []MCPToken{}
	for rows.Next() {
		var (
			t                   MCPToken
			created, expires    string
			lastUsed, revokedAt sql.NullString
		)
		if err := rows.Scan(&t.ID, &t.Name, &t.Prefix, &created, &expires, &lastUsed, &revokedAt); err != nil {
			return nil, fmt.Errorf("scan mcp token: %w", err)
		}
		if t.CreatedAt, err = time.Parse(time.RFC3339, created); err != nil {
			return nil, fmt.Errorf("parse mcp token created_at: %w", err)
		}
		if t.ExpiresAt, err = time.Parse(time.RFC3339, expires); err != nil {
			return nil, fmt.Errorf("parse mcp token expires_at: %w", err)
		}
		if t.LastUsedAt, err = parseOptionalTime(lastUsed); err != nil {
			return nil, err
		}
		if t.RevokedAt, err = parseOptionalTime(revokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate mcp tokens: %w", err)
	}
	return out, nil
}

func parseOptionalTime(v sql.NullString) (*time.Time, error) {
	if !v.Valid {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v.String)
	if err != nil {
		return nil, fmt.Errorf("parse mcp token time: %w", err)
	}
	return &t, nil
}

// RevokeMCPToken revokes an active token owned by userID.
func (s *SessionStore) RevokeMCPToken(ctx context.Context, userID, tokenID int64) error {
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return fmt.Errorf("begin personal MCP token revocation: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := credentialEpoch(ctx, tx, userID); err != nil {
		return fmt.Errorf("authorize personal MCP token revocation: %w", err)
	}
	if err := RevokeMCPTokenWith(ctx, tx, userID, tokenID); err != nil {
		return fmt.Errorf("revoke personal MCP token: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit personal MCP token revocation: %w", err)
	}
	return nil
}

// RevokeMCPTokenWith changes a credential inside the delegated target check transaction.
func RevokeMCPTokenWith(ctx context.Context, ex db.Execer, userID, tokenID int64) error {
	res, err := ex.ExecContext(ctx,
		`UPDATE mcp_tokens SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339), tokenID, userID)
	if err != nil {
		return fmt.Errorf("revoke mcp token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoke mcp token rows: %w", err)
	}
	if n == 0 {
		return ErrMCPTokenNotFound
	}
	return nil
}

// lookupMCPToken resolves a raw bearer token to its owner and token ID. It
// returns sql.ErrNoRows for an unknown, revoked or epoch-mismatched token.
func (s *SessionStore) lookupMCPToken(ctx context.Context, raw string) (*User, int64, error) {
	if !strings.HasPrefix(raw, MCPTokenPrefix) || len(raw) != len(MCPTokenPrefix)+mcpTokenBodyLen {
		return nil, 0, sql.ErrNoRows
	}
	var (
		u       User
		tokenID int64
		expires string
	)
	u.mcpDigest = sessionDigest(raw)
	err := s.db.DB.QueryRowContext(ctx, `
		SELECT t.id, u.id, u.username, COALESCE(u.display_name,''), COALESCE(u.email,''), u.role, t.expires_at, t.session_epoch
		FROM mcp_tokens t JOIN users u ON u.id = t.user_id
		WHERE t.digest = ? AND t.revoked_at IS NULL AND t.session_epoch = u.session_epoch AND `+activeAccountSQL,
		u.mcpDigest,
	).Scan(&tokenID, &u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &expires, &u.sessionEpoch)
	if err != nil {
		return nil, 0, err
	}
	exp, perr := time.Parse(time.RFC3339, expires)
	if perr != nil {
		slog.Warn("mcp token expires_at parse", "err", perr)
		return nil, 0, errSessionInvalid
	}
	if !time.Now().Before(exp) {
		return nil, 0, errSessionExpired
	}
	perms, err := s.LoadPerms(ctx, u.ID)
	if err != nil {
		return nil, 0, err
	}
	u.Perms = perms
	return &u, tokenID, nil
}

// touchMCPToken writes last_used_at for tokenID at most once per lastUsedInterval.
// Errors are logged and ignored: a failed touch must not fail the request.
func (s *SessionStore) touchMCPToken(ctx context.Context, tokenID int64) {
	now := time.Now()
	if v, ok := mcpLastTouch.Load(tokenID); ok {
		if last, isTime := v.(time.Time); isTime && now.Sub(last) < lastUsedInterval {
			return
		}
	}
	mcpLastTouch.Store(tokenID, now)
	if _, err := s.db.DB.ExecContext(ctx,
		`UPDATE mcp_tokens SET last_used_at = ? WHERE id = ?`, now.UTC().Format(time.RFC3339), tokenID,
	); err != nil {
		slog.Debug("mcp token last_used_at", "err", err)
	}
}
