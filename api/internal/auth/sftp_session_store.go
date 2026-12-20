package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// InsertSFTPSession stores a session row (digest only) and returns its id. The session has no service token.
func (s *SessionStore) InsertSFTPSession(ctx context.Context, userID int64, cluster, credential, digest string, epoch int64, expires time.Time) (int64, error) {
	return s.InsertSFTPSessionForToken(ctx, userID, cluster, credential, digest, epoch, expires, 0)
}

// InsertSFTPSessionForToken is InsertSFTPSession for a session minted through service token
// serviceTokenID (0 for none). Revoking that token later ends the session.
func (s *SessionStore) InsertSFTPSessionForToken(ctx context.Context, userID int64, cluster, credential, digest string, epoch int64, expires time.Time, serviceTokenID int64) (int64, error) {
	uid, err := s.sftpGeneration(ctx, cluster)
	if err != nil {
		return 0, fmt.Errorf("resolve sftp session registration: %w", err)
	}
	session := SFTPSession{UserID: userID, Cluster: cluster, Credential: credential, SessionEpoch: epoch, ExpiresAt: expires}
	return insertSFTPSession(ctx, s.db.DB, session, digest, uid, serviceTokenID)
}

func insertSFTPSession(ctx context.Context, ex db.Execer, session SFTPSession, digest, uid string, serviceTokenID int64) (int64, error) {
	id := newRandomID()
	tokenRef := sql.NullInt64{Int64: serviceTokenID, Valid: serviceTokenID != 0}
	result, err := ex.ExecContext(ctx, `INSERT INTO sftp_sessions(id,user_id,cluster,credential,digest,session_epoch,expires_at,service_token_id,registration_uid)
 SELECT ?,u.id,?,?,?,u.session_epoch,?,?,? FROM users u WHERE u.id=? AND u.session_epoch=? AND `+activeAccountSQL+`
 AND (CAST(? AS BIGINT)=0 OR EXISTS(SELECT 1 FROM sftp_service_tokens WHERE id=? AND cluster=? AND registration_uid=? AND revoked_at IS NULL))`,
		id, session.Cluster, session.Credential, digest, session.ExpiresAt.UTC().Format(time.RFC3339), tokenRef, uid, session.UserID, session.SessionEpoch,
		serviceTokenID, serviceTokenID, session.Cluster, uid)
	if err != nil {
		return 0, fmt.Errorf("insert sftp session: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("check inserted sftp sessions: %w", err)
	}
	if n != 1 {
		return 0, sql.ErrNoRows
	}
	return id, nil
}

const sftpLiveSessionSQL = `s.revoked_at IS NULL AND s.session_epoch=u.session_epoch AND ` + activeAccountSQL + `
	AND (s.service_token_id IS NULL OR EXISTS(SELECT 1 FROM sftp_service_tokens t WHERE t.id=s.service_token_id
	AND t.cluster=s.cluster AND t.registration_uid=s.registration_uid AND t.revoked_at IS NULL))`

// LookupSFTPSession joins users and requires revoked_at IS NULL, session_epoch = users.session_epoch
// and not expired. sql.ErrNoRows / errSessionExpired / errSessionInvalid like lookupMCPToken (mcptokens.go:294).
func (s *SessionStore) LookupSFTPSession(ctx context.Context, digest string) (*User, SFTPSession, error) {
	var (
		u       User
		sess    SFTPSession
		uid     string
		expires string
	)
	err := s.db.DB.QueryRowContext(ctx, `
		SELECT s.id, s.user_id, s.cluster, s.credential, s.session_epoch, s.expires_at,
		       u.username,COALESCE(u.display_name,''),COALESCE(u.email,''),u.role,s.registration_uid
		FROM sftp_sessions s JOIN users u ON u.id = s.user_id
		WHERE s.digest = ? AND `+sftpLiveSessionSQL,
		digest,
	).Scan(&sess.ID, &sess.UserID, &sess.Cluster, &sess.Credential, &sess.SessionEpoch, &expires,
		&u.Username, &u.DisplayName, &u.Email, &u.Role, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, SFTPSession{}, sql.ErrNoRows
	}
	if err != nil {
		return nil, SFTPSession{}, fmt.Errorf("look up SFTP session: %w", err)
	}
	if !s.validSFTPGeneration(ctx, sess.Cluster, uid) {
		return nil, SFTPSession{}, sql.ErrNoRows
	}
	u.ID = sess.UserID
	exp, perr := parseSFTPTime(expires)
	if perr != nil {
		slog.Warn("sftp session expires_at parse", "err", perr)
		return nil, SFTPSession{}, errSessionInvalid
	}
	sess.ExpiresAt = exp
	if !time.Now().Before(exp) {
		return nil, SFTPSession{}, errSessionExpired
	}
	perms, err := s.LoadPerms(ctx, u.ID)
	if err != nil {
		return nil, SFTPSession{}, err
	}
	u.Perms = perms
	return &u, sess, nil
}

// SlideSFTPSession sets expires_at on a live session (RevokedAt must be NULL). Callers throttle to once a minute.
func (s *SessionStore) SlideSFTPSession(ctx context.Context, id int64, expires time.Time) error {
	if _, err := s.db.DB.ExecContext(ctx,
		`UPDATE sftp_sessions SET expires_at = ? WHERE id = ? AND revoked_at IS NULL`,
		expires.UTC().Format(time.RFC3339), id); err != nil {
		return fmt.Errorf("slide sftp session: %w", err)
	}
	return nil
}

// sftpDigestBatch appends only placeholders to a fixed query. Each digest
// remains a bound parameter and callers cap each batch at 500 entries.
func sftpDigestBatch(query string, digests []string, args ...any) (string, []any) {
	var stmt strings.Builder
	stmt.WriteString(query)
	stmt.WriteString(" IN (")
	for i, digest := range digests {
		if i > 0 {
			stmt.WriteByte(',')
		}
		stmt.WriteByte('?')
		args = append(args, digest)
	}
	stmt.WriteByte(')')
	return stmt.String(), args
}

// CheckSFTPSessions returns invalid digests in request order. Verify the
// endpoint once and bound the time under the revocation lock to one batch
// lookup and at most one update, even for 500 open connections.
func (s *SessionStore) CheckSFTPSessions(ctx context.Context, cluster string, digests []string) ([]string, error) {
	revoked := []string{}
	if len(digests) == 0 {
		return revoked, nil
	}
	if len(digests) > sftpMaxCheckDigests {
		return nil, fmt.Errorf("check sftp sessions: %d digests exceeds %d", len(digests), sftpMaxCheckDigests)
	}
	uid, err := s.sftpGeneration(ctx, cluster)
	if err != nil {
		return nil, fmt.Errorf("resolve registration for sftp session checks: %w", err)
	}
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin sftp session checks: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := verifySFTPService(ctx, tx, cluster, uid); err != nil {
		return nil, fmt.Errorf("authorize sftp session checks: %w", err)
	}
	live, err := liveSFTPSessions(ctx, tx, cluster, uid, digests)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	renew := make([]string, 0, len(live))
	for _, digest := range digests {
		if now.Before(live[digest]) {
			renew = append(renew, digest)
		} else {
			revoked = append(revoked, digest)
		}
	}
	// Each live connection gets its full sliding lifetime (FR-018).
	if len(renew) > 0 {
		stmt, args := sftpDigestBatch(`UPDATE sftp_sessions SET expires_at=?
			WHERE cluster=? AND registration_uid=? AND revoked_at IS NULL AND digest`,
			renew, now.Add(sftpSessionTTL).UTC().Format(time.RFC3339), cluster, uid)
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, fmt.Errorf("slide checked sftp sessions: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit sftp session checks: %w", err)
	}
	return revoked, nil
}

func liveSFTPSessions(ctx context.Context, tx *sql.Tx, cluster, uid string, digests []string) (map[string]time.Time, error) {
	stmt, args := sftpDigestBatch(`SELECT s.digest,s.expires_at FROM sftp_sessions s JOIN users u ON u.id=s.user_id
		WHERE `+sftpLiveSessionSQL+` AND s.cluster=? AND s.registration_uid=? AND s.digest`, digests, cluster, uid)
	rows, err := tx.QueryContext(ctx, stmt, args...)
	if err != nil {
		return nil, fmt.Errorf("query active sftp sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	live := make(map[string]time.Time, len(digests))
	for rows.Next() {
		var digest, expires string
		if err := rows.Scan(&digest, &expires); err != nil {
			return nil, fmt.Errorf("scan active sftp session: %w", err)
		}
		exp, err := parseSFTPTime(expires)
		if err != nil {
			slog.Warn("sftp session expires_at parse", "err", err)
			continue
		}
		live[digest] = exp
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active sftp sessions: %w", err)
	}
	return live, nil
}
