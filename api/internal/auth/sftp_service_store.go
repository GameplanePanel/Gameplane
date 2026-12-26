package auth

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"time"
)

// InsertSFTPServiceToken stores a service token digest for cluster. The transaction refuses
// a third active token for the same cluster with ErrSFTPServiceTokenLimit.
func (s *SessionStore) InsertSFTPServiceToken(ctx context.Context, cluster, digest, prefix string) (SFTPServiceToken, error) {
	return s.insertServiceToken(ctx, cluster, digest, prefix, false)
}

// insertServiceToken serializes chart enrollment, limit checks and rotation
// with administrator issuance and revocation.
func (s *SessionStore) insertServiceToken(ctx context.Context, cluster, digest, prefix string, seeded bool) (SFTPServiceToken, error) {
	uid, err := s.sftpGeneration(ctx, cluster)
	if err != nil {
		return SFTPServiceToken{}, err
	}
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return SFTPServiceToken{}, fmt.Errorf("insert sftp service token: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := s.authorizeSFTPManagement(ctx, tx, cluster, uid, "sftp:tokens:read", "sftp:tokens:issue"); err != nil {
		return SFTPServiceToken{}, fmt.Errorf("authorize SFTP service token issuance: %w", err)
	}
	tok, err := storeSFTPServiceToken(ctx, tx, cluster, uid, digest, prefix, seeded)
	if err != nil {
		return SFTPServiceToken{}, err
	}
	if err := tx.Commit(); err != nil {
		return SFTPServiceToken{}, fmt.Errorf("insert sftp service token: commit: %w", err)
	}
	return tok, nil
}

func storeSFTPServiceToken(ctx context.Context, tx *sql.Tx, cluster, uid, digest, prefix string, seeded bool) (SFTPServiceToken, error) {
	seededFlag := 0
	if seeded {
		known, err := bindStoredSFTPSeed(ctx, tx, cluster, uid, digest)
		if err != nil || known {
			return SFTPServiceToken{}, err
		}
		if err := revokeSeededServiceTokensTx(ctx, tx, cluster, uid); err != nil {
			return SFTPServiceToken{}, fmt.Errorf("insert sftp service token: %w", err)
		}
		seededFlag = 1
	}
	if err := checkSFTPTokenLimit(ctx, tx, cluster, uid); err != nil {
		return SFTPServiceToken{}, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	tok := SFTPServiceToken{
		ID:        newRandomID(),
		Cluster:   cluster,
		Prefix:    prefix,
		CreatedAt: now,
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO sftp_service_tokens(id, cluster, digest, prefix, created_at, seeded,registration_uid) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		tok.ID, cluster, digest, prefix, now.Format(time.RFC3339), seededFlag, uid); err != nil {
		return SFTPServiceToken{}, fmt.Errorf("insert sftp service token: %w", err)
	}
	return tok, nil
}

func checkSFTPTokenLimit(ctx context.Context, tx *sql.Tx, cluster, uid string) error {
	var active int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sftp_service_tokens WHERE cluster = ? AND registration_uid = ? AND revoked_at IS NULL`, cluster, uid,
	).Scan(&active); err != nil {
		return fmt.Errorf("count active SFTP service tokens: %w", err)
	}
	if active >= SFTPMaxActiveServiceTokens {
		return ErrSFTPServiceTokenLimit
	}
	return nil
}

// ListSFTPServiceTokens includes recently revoked tokens in the internal
// history for 30 days. Older revocations still prevent re-enrollment.
func (s *SessionStore) ListSFTPServiceTokens(ctx context.Context, cluster string) ([]SFTPServiceToken, error) {
	uid, err := s.sftpGeneration(ctx, cluster)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.DB.QueryContext(ctx,
		`SELECT id, cluster, prefix, created_at, last_used_at, revoked_at FROM sftp_service_tokens
		WHERE cluster = ? AND registration_uid=? AND (revoked_at IS NULL OR revoked_at >= ?)
		ORDER BY created_at DESC, id DESC`, cluster, uid, time.Now().UTC().Add(-sftpRevokedListWindow).Format(time.RFC3339))
	if err != nil {
		return nil, fmt.Errorf("list sftp service tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []SFTPServiceToken{}
	for rows.Next() {
		var (
			t        SFTPServiceToken
			created  string
			lastUsed sql.NullString
			revoked  sql.NullString
		)
		if err := rows.Scan(&t.ID, &t.Cluster, &t.Prefix, &created, &lastUsed, &revoked); err != nil {
			return nil, fmt.Errorf("scan sftp service token: %w", err)
		}
		if t.CreatedAt, err = parseSFTPTime(created); err != nil {
			return nil, err
		}
		if t.LastUsedAt, err = parseOptionalTime(lastUsed); err != nil {
			return nil, err
		}
		if t.RevokedAt, err = parseOptionalTime(revoked); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate sftp service tokens: %w", err)
	}
	return out, nil
}

// RevokeSFTPServiceToken revokes an active service token of cluster. ErrSFTPNotFound otherwise.
// The sessions minted through the token are revoked in the same transaction.
func (s *SessionStore) RevokeSFTPServiceToken(ctx context.Context, cluster string, id int64) error {
	uid, err := s.sftpGeneration(ctx, cluster)
	if err != nil {
		return fmt.Errorf("resolve registration to revoke sftp service token: %w", err)
	}
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return fmt.Errorf("revoke sftp service token: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := s.authorizeSFTPManagement(ctx, tx, cluster, uid, "sftp:tokens:read", "sftp:tokens:revoke"); err != nil {
		return fmt.Errorf("authorize SFTP service token revocation: %w", err)
	}
	exists, err := sftpExists(ctx, tx, `SELECT 1 FROM sftp_service_tokens WHERE id=? AND cluster=? AND registration_uid=?`, id, cluster, uid)
	if err != nil {
		return fmt.Errorf("check sftp service token registration: %w", err)
	}
	if !exists {
		return ErrSFTPNotFound
	}
	revoked, err := revokeServiceTokenTx(ctx, tx, cluster, id)
	if err != nil {
		return fmt.Errorf("revoke sftp service token: %w", err)
	}
	if !revoked {
		return ErrSFTPNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("revoke sftp service token: commit: %w", err)
	}
	return nil
}

// revokeServiceTokenTx revokes the active token id of cluster and every unrevoked session minted through
// it, inside tx. It reports false when no active token matched.
func revokeServiceTokenTx(ctx context.Context, tx *sql.Tx, cluster string, id int64) (bool, error) {
	res, err := tx.ExecContext(ctx,
		`UPDATE sftp_service_tokens SET revoked_at = ? WHERE id = ? AND cluster = ? AND revoked_at IS NULL`,
		sftpNow(), id, cluster)
	if err != nil {
		return false, fmt.Errorf("revoke sftp service token: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("revoke sftp service token rows: %w", err)
	}
	if n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE sftp_sessions SET revoked_at = ? WHERE service_token_id = ? AND revoked_at IS NULL`,
		sftpNow(), id); err != nil {
		return false, fmt.Errorf("revoke sftp service token sessions: %w", err)
	}
	return true, nil
}

// A new seed supersedes the current and pre-upgrade seeds. Never mutate
// credentials or sessions pinned to another registration with the same name.
func revokeSeededServiceTokensTx(ctx context.Context, tx *sql.Tx, cluster, uid string) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM sftp_service_tokens WHERE cluster = ? AND seeded = 1 AND revoked_at IS NULL
		AND (registration_uid = ? OR registration_uid = '')`, cluster, uid)
	if err != nil {
		return fmt.Errorf("list seeded sftp service tokens: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan seeded sftp service token: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate seeded sftp service tokens: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close seeded sftp service tokens: %w", err)
	}
	for _, id := range ids {
		if _, err := revokeServiceTokenTx(ctx, tx, cluster, id); err != nil {
			return err
		}
	}
	return nil
}

// LookupSFTPServiceToken resolves a token digest to its row. sql.ErrNoRows when unknown or revoked.
func (s *SessionStore) LookupSFTPServiceToken(ctx context.Context, digest string) (id int64, cluster string, err error) {
	var uid string
	err = s.db.DB.QueryRowContext(ctx,
		`SELECT id, cluster,registration_uid FROM sftp_service_tokens WHERE digest = ? AND revoked_at IS NULL`, digest,
	).Scan(&id, &cluster, &uid)
	if err != nil {
		return 0, "", fmt.Errorf("lookup sftp service token: %w", err)
	}
	if !s.validSFTPGeneration(ctx, cluster, uid) {
		return 0, "", sql.ErrNoRows
	}
	return id, cluster, nil
}

// TouchSFTPServiceToken writes last_used_at for a service token at most once a minute.
// Errors are logged only.
func (s *SessionStore) TouchSFTPServiceToken(ctx context.Context, id int64) {
	if !sftpTouchDue(fmt.Sprintf("svc/%d", id)) {
		return
	}
	if _, err := s.db.DB.ExecContext(ctx,
		`UPDATE sftp_service_tokens SET last_used_at = ? WHERE id = ?`, sftpNow(), id); err != nil {
		slog.Warn("sftp touch service token", "err", err)
	}
}
