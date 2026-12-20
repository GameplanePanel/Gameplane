package db

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ShareLink is a signed, expiring, revocable token granting read access to a
// single GameServer's status and connection address, optionally with start capability.
type ShareLink struct {
	ID         string     // unique identifier
	Cluster    string     // cluster identifier
	Namespace  string     // Kubernetes namespace
	ServerName string     // GameServer name
	ServerUID  string     // GameServer metadata.uid at mint time; "" for legacy links minted before migration 013
	CreatedBy  int64      // user ID who created it
	CanStart   bool       // whether the link grants start capability
	ExpiresAt  *time.Time // nil = never expires; matches RevokedAt/LastUsed's pattern
	RevokedAt  *time.Time // NULL = active; set for audit trail
	CreatedAt  time.Time  // when created
	LastUsed   *time.Time // when last accessed via LookupShareLink
}

// ErrShareLinkInvalid is returned by LookupShareLink when a token is unknown,
// expired, or revoked. The caller cannot distinguish between these cases —
// an attacker probing tokens must not learn that one existed.
var ErrShareLinkInvalid = errors.New("invalid share link")

// ErrShareLinkExpiryInvalid is returned by CreateShareLink when a given
// expiry timestamp is invalid (zero or not strictly in the future). A nil
// expiry (never expires) is always valid and skips this check entirely.
var ErrShareLinkExpiryInvalid = errors.New("share link expiry invalid")

// ErrShareLinkNotFound is returned by RevokeServerShare when no share link with
// that id belongs to the given cluster, namespace and server. httperr
// classifies it as 404.
var ErrShareLinkNotFound = errors.New("share link not found")

// CreateShareLink mints a share link that is not bound to a GameServer UID
// (server_uid is stored empty). Such a link is validated by the public
// handlers with the creationTimestamp check only; the API create handler uses
// CreateShareLinkForServer instead.
func (s *Store) CreateShareLink(ctx context.Context, cluster, ns, serverName string, createdBy int64, canStart bool, expiresAt *time.Time) (rawToken string, link ShareLink, err error) {
	return s.CreateShareLinkForServer(ctx, cluster, ns, serverName, "", createdBy, canStart, expiresAt)
}

// CreateShareLinkForServer mints a new share link bound to serverUID (the
// GameServer's metadata.uid) and returns the raw token, which is never stored
// and never recoverable afterwards. expiresAt is optional: nil means the link
// never expires. When non-nil it must be strictly in the future; there is no
// maximum lifetime. An empty serverUID stores a legacy-style unbound link.
func (s *Store) CreateShareLinkForServer(ctx context.Context, cluster, ns, serverName, serverUID string, createdBy int64, canStart bool, expiresAt *time.Time) (rawToken string, link ShareLink, err error) {
	return CreateShareLinkForServerIn(ctx, s.DB, cluster, ns, serverName, serverUID, createdBy, canStart, expiresAt)
}

// CreateShareLinkForServerIn mints the link in the caller's owner transaction.
func CreateShareLinkForServerIn(ctx context.Context, ex Execer, cluster, ns, serverName, serverUID string, createdBy int64, canStart bool, expiresAt *time.Time) (rawToken string, link ShareLink, err error) {
	if cluster == "" {
		cluster = "local"
	}
	// Validate expiry, when one is given. A nil expiresAt means "never
	// expires" and bypasses this check entirely.
	now := time.Now()
	if expiresAt != nil {
		if expiresAt.IsZero() {
			return "", ShareLink{}, fmt.Errorf("share link expiry: %w", ErrShareLinkExpiryInvalid)
		}
		// The persisted UTC timestamp has whole-second precision. It must
		// still be in the future after conversion to the stored form.
		if !expiresAt.Truncate(time.Second).After(now) {
			return "", ShareLink{}, fmt.Errorf("share link expiry in the past: %w", ErrShareLinkExpiryInvalid)
		}
	}

	// Generate a random ID (12 bytes base64-encoded).
	id := generateShareLinkID()

	// Generate a random token (32 bytes base64-encoded).
	rawToken = generateShareLinkToken()

	// Hash the token with SHA-256.
	tokenHash := hashShareLinkToken(rawToken)

	// Insert into the database.
	canStartInt := 0
	if canStart {
		canStartInt = 1
	}
	// created_at is generated here in Go (RFC3339 UTC), not via SQL
	// datetime('now') — see the migration's header comment for why.
	createdAt := now.UTC()
	var expiresAtArg any
	if expiresAt != nil {
		expiresAtArg = expiresAt.Format(time.RFC3339)
	}
	if serverUID == "" {
		// An unbound link leaves server_uid to its column default (''), so this
		// insert is the same one CreateShareLink issued before migration 013.
		_, err = ex.ExecContext(ctx,
			`INSERT INTO share_links(id, cluster, namespace, server_name, created_by, can_start, token_hash, expires_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, cluster, ns, serverName, createdBy, canStartInt, tokenHash, expiresAtArg, createdAt.Format(time.RFC3339))
	} else {
		_, err = ex.ExecContext(ctx,
			`INSERT INTO share_links(id, cluster, namespace, server_name, server_uid, created_by, can_start, token_hash, expires_at, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, cluster, ns, serverName, serverUID, createdBy, canStartInt, tokenHash, expiresAtArg, createdAt.Format(time.RFC3339))
	}
	if err != nil {
		return "", ShareLink{}, fmt.Errorf("insert share link: %w", err)
	}

	// Return the raw token (never persisted) and the link metadata. Copy the
	// caller's expiresAt value rather than storing their pointer, so the
	// returned struct is not aliased to memory the caller may still mutate.
	var expiresAtCopy *time.Time
	if expiresAt != nil {
		v := *expiresAt
		expiresAtCopy = &v
	}
	link = ShareLink{
		ID:         id,
		Cluster:    cluster,
		Namespace:  ns,
		ServerName: serverName,
		ServerUID:  serverUID,
		CreatedBy:  createdBy,
		CanStart:   canStart,
		ExpiresAt:  expiresAtCopy,
		CreatedAt:  createdAt,
	}

	return rawToken, link, nil
}

// LookupShareLink resolves a raw token. It returns ErrShareLinkInvalid for an
// unknown, expired, or revoked token — the caller cannot distinguish these cases.
// This is a pure read operation. Call TouchShareLink separately to update last_used.
func (s *Store) LookupShareLink(ctx context.Context, rawToken string) (ShareLink, error) {
	return LookupShareLinkIn(ctx, s.DB, rawToken)
}

// LookupShareLinkIn allows a public request to read the token and the
// creator's effective access in the same database snapshot.
func LookupShareLinkIn(ctx context.Context, q Reader, rawToken string) (ShareLink, error) {
	// Hash the token.
	tokenHash := hashShareLinkToken(rawToken)

	// Query by hash for O(1) lookup.
	var link ShareLink
	var canStartInt int
	var revokedAtStr sql.NullString
	var lastUsedStr sql.NullString
	var expiresAtStr sql.NullString
	var createdAtStr string

	err := q.QueryRowContext(ctx,
		`SELECT id, cluster, namespace, server_name, server_uid, created_by, can_start, expires_at, revoked_at, created_at, last_used
		 FROM share_links WHERE token_hash = ?`,
		tokenHash).Scan(
		&link.ID,
		&link.Cluster,
		&link.Namespace,
		&link.ServerName,
		&link.ServerUID,
		&link.CreatedBy,
		&canStartInt,
		&expiresAtStr,
		&revokedAtStr,
		&createdAtStr,
		&lastUsedStr,
	)

	if errors.Is(err, sql.ErrNoRows) {
		return ShareLink{}, ErrShareLinkInvalid
	}
	if err != nil {
		return ShareLink{}, fmt.Errorf("lookup share link: %w", err)
	}

	// Parse timestamps. expires_at is nullable: nil means the link never expires.
	if expiresAtStr.Valid {
		expiresAt, err := time.Parse(time.RFC3339, expiresAtStr.String)
		if err != nil {
			return ShareLink{}, fmt.Errorf("parse expires_at: %w", err)
		}
		link.ExpiresAt = &expiresAt
	}

	createdAt, err := time.Parse(time.RFC3339, createdAtStr)
	if err != nil {
		return ShareLink{}, fmt.Errorf("parse created_at: %w", err)
	}
	link.CreatedAt = createdAt

	// Parse revoked_at if present.
	if revokedAtStr.Valid {
		revokedAt, err := time.Parse(time.RFC3339, revokedAtStr.String)
		if err != nil {
			return ShareLink{}, fmt.Errorf("parse revoked_at: %w", err)
		}
		link.RevokedAt = &revokedAt
	}

	// Parse last_used if present.
	if lastUsedStr.Valid {
		lastUsed, err := time.Parse(time.RFC3339, lastUsedStr.String)
		if err != nil {
			return ShareLink{}, fmt.Errorf("parse last_used: %w", err)
		}
		link.LastUsed = &lastUsed
	}

	// Convert can_start from int.
	link.CanStart = canStartInt != 0

	// Check if the link is revoked.
	if link.RevokedAt != nil {
		return ShareLink{}, ErrShareLinkInvalid
	}

	// Check if the link is expired. A nil ExpiresAt means it never expires,
	// so the expiry check is skipped entirely.
	if link.ExpiresAt != nil && !time.Now().Before(*link.ExpiresAt) {
		return ShareLink{}, ErrShareLinkInvalid
	}

	return link, nil
}

// ListShareLinks returns all share links for a given server (cluster, namespace, server_name),
// active and revoked alike. Results are ordered by created_at descending.
func (s *Store) ListShareLinks(ctx context.Context, cluster, ns, serverName string) ([]ShareLink, error) {
	if cluster == "" {
		cluster = "local"
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, cluster, namespace, server_name, server_uid, created_by, can_start, expires_at, revoked_at, created_at, last_used
		 FROM share_links WHERE cluster = ? AND namespace = ? AND server_name = ?
		 ORDER BY created_at DESC`,
		cluster, ns, serverName)
	if err != nil {
		return nil, fmt.Errorf("list share links: %w", err)
	}
	defer func() {
		_ = rows.Close() // rows.Close error is already checked via rows.Err() below
	}()

	var links []ShareLink
	for rows.Next() {
		var link ShareLink
		var canStartInt int
		var revokedAtStr sql.NullString
		var lastUsedStr sql.NullString
		var expiresAtStr sql.NullString
		var createdAtStr string

		if err := rows.Scan(
			&link.ID,
			&link.Cluster,
			&link.Namespace,
			&link.ServerName,
			&link.ServerUID,
			&link.CreatedBy,
			&canStartInt,
			&expiresAtStr,
			&revokedAtStr,
			&createdAtStr,
			&lastUsedStr,
		); err != nil {
			return nil, fmt.Errorf("scan share link: %w", err)
		}

		// Parse timestamps. expires_at is nullable: nil means the link never expires.
		if expiresAtStr.Valid {
			expiresAt, err := time.Parse(time.RFC3339, expiresAtStr.String)
			if err != nil {
				return nil, fmt.Errorf("parse expires_at: %w", err)
			}
			link.ExpiresAt = &expiresAt
		}

		createdAt, err := time.Parse(time.RFC3339, createdAtStr)
		if err != nil {
			return nil, fmt.Errorf("parse created_at: %w", err)
		}
		link.CreatedAt = createdAt

		// Parse revoked_at if present.
		if revokedAtStr.Valid {
			revokedAt, err := time.Parse(time.RFC3339, revokedAtStr.String)
			if err != nil {
				return nil, fmt.Errorf("parse revoked_at: %w", err)
			}
			link.RevokedAt = &revokedAt
		}

		// Parse last_used if present.
		if lastUsedStr.Valid {
			lastUsed, err := time.Parse(time.RFC3339, lastUsedStr.String)
			if err != nil {
				return nil, fmt.Errorf("parse last_used: %w", err)
			}
			link.LastUsed = &lastUsed
		}

		// Convert can_start from int.
		link.CanStart = canStartInt != 0

		links = append(links, link)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate share links: %w", err)
	}

	return links, nil
}

// Use the same server identity for edits and revocation as for public reads.
// A UID is authoritative. Only rows minted before migration 013 use the time
// fallback. Compare RFC3339 instants including any stored UTC offset.
const (
	shareScope = ` WHERE cluster = ? AND namespace = ? AND server_name = ?
	AND CASE WHEN server_uid <> '' THEN server_uid = ? ELSE `
	postgresShareScope = shareScope + `created_at::timestamptz >= CAST(? AS text)::timestamptz END`
	sqliteShareScope   = shareScope + `julianday(created_at) >= julianday(?) END`
)

// SetShareLinkCanStart changes the wake permission on an active link for this
// incarnation of the server. Legacy links use the same creation-time fallback
// as public share resolution. The token, expiry and revocation are untouched.
func (s *Store) SetShareLinkCanStart(ctx context.Context, cluster, ns, serverName, id, serverUID string, serverCreatedAt time.Time, canStart bool) error {
	return s.SetShareLinkCanStartIn(ctx, s.DB, cluster, ns, serverName, id, serverUID, serverCreatedAt, canStart)
}

// SetShareLinkCanStartIn edits a personal link after its owner was checked
// under the same transaction.
func (s *Store) SetShareLinkCanStartIn(ctx context.Context, ex Execer, cluster, ns, serverName, id, serverUID string, serverCreatedAt time.Time, canStart bool) error {
	if cluster == "" {
		cluster = "local"
	}
	value := 0
	if canStart {
		value = 1
	}
	const (
		update         = "UPDATE share_links SET can_start = ?"
		active         = " AND id = ? AND revoked_at IS NULL AND (expires_at IS NULL OR "
		sqliteUpdate   = update + sqliteShareScope + active + "julianday(expires_at) > julianday(?))"
		postgresUpdate = update + postgresShareScope + active + "expires_at::timestamptz > CAST(? AS text)::timestamptz)"
	)
	query := sqliteUpdate
	if s.Driver == "postgres" {
		query = postgresUpdate
	}
	result, err := ex.ExecContext(ctx, query, value, cluster, ns, serverName, serverUID,
		serverCreatedAt.UTC().Format(time.RFC3339Nano), id, time.Now().UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("update share link wake permission: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("updated share link count: %w", err)
	}
	if n == 0 {
		return ErrShareLinkNotFound
	}
	return nil
}

// RevokeServerShare records the first revocation of one link. An absent or
// out-of-scope ID produces the same error, even after server replacement.
func (s *Store) RevokeServerShare(ctx context.Context, cluster, ns, serverName, id, serverUID string, createdAt time.Time) error {
	return s.RevokeServerShareIn(ctx, s.DB, cluster, ns, serverName, id, serverUID, createdAt)
}

// RevokeServerShareIn retires one link in the same transaction as the
// current issuer and server checks.
func (s *Store) RevokeServerShareIn(ctx context.Context, ex Execer, cluster, ns, serverName, id, serverUID string, createdAt time.Time) error {
	if id == "" {
		return ErrShareLinkNotFound
	}
	return s.revokeServerShares(ctx, ex, cluster, ns, serverName, serverUID, createdAt, id, 0)
}

// RevokeServerShares retires the links for a deleted server.
// Cleanup may run after a new server with the same name has already issued links.
func (s *Store) RevokeServerShares(ctx context.Context, cluster, ns, serverName, serverUID string, createdAt time.Time) error {
	return s.revokeServerShares(ctx, s.DB, cluster, ns, serverName, serverUID, createdAt, "", 0)
}

// RevokeTransferredServerShares preserves links the new owner could have
// issued between the ownership patch and this cleanup.
func (s *Store) RevokeTransferredServerShares(ctx context.Context, cluster, ns, serverName, serverUID string, createdAt time.Time, recipientID int64) error {
	return s.RevokeTransferredServerSharesIn(ctx, s.DB, cluster, ns, serverName, serverUID, createdAt, recipientID)
}

// RevokeTransferredServerSharesIn lets the audit writer consume the ownership
// receipt and retire the old links in the same database transaction.
func (s *Store) RevokeTransferredServerSharesIn(ctx context.Context, ex Execer, cluster, ns, serverName, serverUID string, createdAt time.Time, recipientID int64) error {
	if recipientID <= 0 {
		return errors.New("invalid share transfer recipient")
	}
	return s.revokeServerShares(ctx, ex, cluster, ns, serverName, serverUID, createdAt, "", recipientID)
}

func (s *Store) revokeServerShares(ctx context.Context, ex Execer, cluster, ns, serverName, serverUID string, createdAt time.Time, id string, recipientID int64) error {
	if cluster == "" {
		cluster = "local"
	}
	const revoke = "UPDATE share_links SET revoked_at = COALESCE(revoked_at, ?)"
	query := revoke + sqliteShareScope
	if s.Driver == "postgres" {
		query = revoke + postgresShareScope
	}
	args := []any{time.Now().UTC().Format(time.RFC3339), cluster, ns, serverName, serverUID, createdAt.UTC().Format(time.RFC3339Nano)}
	if recipientID > 0 {
		query += " AND created_by <> ?"
		args = append(args, recipientID)
	}
	if id != "" {
		query += " AND id = ?"
		args = append(args, id)
	} else {
		query += " AND revoked_at IS NULL"
	}
	res, err := ex.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("revoke server shares: %w", err)
	}
	if id == "" {
		return nil
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("revoked share link count: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("revoke share link %q: %w", id, ErrShareLinkNotFound)
	}
	return nil
}

// TouchShareLink records a successful use after the handler has verified
// that the link still refers to the same server.
func (s *Store) TouchShareLink(ctx context.Context, id string) error {
	lastUsed := time.Now().UTC().Format(time.RFC3339)
	_, err := s.DB.ExecContext(ctx,
		`UPDATE share_links SET last_used = ? WHERE id = ?`,
		lastUsed, id)
	if err != nil {
		return fmt.Errorf("touch share link: %w", err)
	}
	return nil
}

// generateShareLinkID generates a random 12-byte string encoded as base64-url.
func generateShareLinkID() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// generateShareLinkToken generates a random 32-byte token encoded as base64-url.
func generateShareLinkToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashShareLinkToken returns the hex-encoded SHA-256 hash of the raw token.
func hashShareLinkToken(rawToken string) string {
	h := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(h[:])
}
