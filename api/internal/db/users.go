package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// DeleteUser removes a user account and every row tied to it, in one
// transaction: the account's SSO links, preferences, sessions, API tokens,
// role bindings, and telemetry notice acks are deleted, and the share links
// it created are revoked (revocation, not a delete, keeps their audit trail).
// The account's SFTP keys, SFTP password and SFTP sessions (spec 040) are deleted too.
// The rows are removed explicitly rather than left to ON DELETE CASCADE,
// because the shipped SQLite DSN runs with foreign keys off. Deleting an
// unknown id is a no-op.
func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	tx, err := s.BeginUserManagement(ctx)
	if err != nil {
		return fmt.Errorf("delete user: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := s.DeleteUserTx(ctx, tx, userID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("delete user: commit: %w", err)
	}
	return nil
}

// DeleteUserTx removes the account inside an existing management transaction.
func (s *Store) DeleteUserTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	revokedAt := time.Now().UTC().Format(time.RFC3339)
	if _, err := tx.ExecContext(ctx,
		`UPDATE share_links SET revoked_at = ? WHERE created_by = ? AND revoked_at IS NULL`,
		revokedAt, userID); err != nil {
		return fmt.Errorf("delete user: revoke share links: %w", err)
	}
	// Keep the pending account disabled and its reviewed assignments intact.
	// Without an original issuer, only a primary admin can renew the link.
	if _, err := tx.ExecContext(ctx,
		`UPDATE member_account_invitations SET issuer_id=NULLIF(issuer_id,?), token_issuer_id=NULL,
			token_hash=NULL, expires_at=0, attempted_at=0, delivered=0
			WHERE issuer_id=? OR token_issuer_id=?`, userID, userID, userID); err != nil {
		return fmt.Errorf("delete user: invalidate issued setup links: %w", err)
	}
	for _, stmt := range []string{
		`DELETE FROM member_account_invitations WHERE user_id = ?`,
		`DELETE FROM oidc_links WHERE user_id = ?`,
		`DELETE FROM user_preferences WHERE user_id = ?`,
		`DELETE FROM sessions WHERE user_id = ?`,
		`DELETE FROM api_tokens WHERE user_id = ?`,
		`DELETE FROM mcp_tokens WHERE user_id = ?`,
		`DELETE FROM sftp_ssh_keys WHERE user_id = ?`,
		`DELETE FROM sftp_passwords WHERE user_id = ?`,
		`DELETE FROM sftp_sessions WHERE user_id = ?`,
		`DELETE FROM user_installed_themes WHERE user_id = ?`,
		`DELETE FROM server_access_member_roles WHERE user_id = ?`,
		`DELETE FROM server_access_memberships WHERE user_id = ?`,
		`DELETE FROM access_blocks WHERE subject_user = ?`,
		`DELETE FROM access_reset_review WHERE subject_id = ?`,
		`DELETE FROM workload_preview_receipts WHERE actor_id = ?`,
	} {
		if _, err := tx.ExecContext(ctx, stmt, userID); err != nil {
			return fmt.Errorf("delete user: %s: %w", stmt, err)
		}
	}
	if err := s.DeleteUserBindings(ctx, tx, userID); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if err := s.DeleteNoticeAcksForUser(ctx, tx, userID); err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, userID); err != nil {
		return fmt.Errorf("delete user: users row: %w", err)
	}
	return nil
}
