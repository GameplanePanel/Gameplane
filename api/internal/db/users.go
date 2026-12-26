package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// DeleteUser removes the account's sign-in data, role bindings, preferences
// and telemetry notice acknowledgements. Revoke shares and retain closed
// access-reset evidence in the same transaction.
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
// docs/panel-recovery.md removes an account with the panel stopped (restore,
// step 5) and names the same tables: keep the two in step.
func (s *Store) DeleteUserTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	return s.DeleteUserAsTx(ctx, tx, userID, 0)
}

// DeleteUserAsTx records the deleting principal on outstanding reset reviews.
// A system deletion has no reviewer. Neither case replaces a human decision.
func (s *Store) DeleteUserAsTx(ctx context.Context, tx *sql.Tx, userID, actorID int64) error {
	if _, err := tx.ExecContext(ctx, `UPDATE access_reset_review SET disposition='account-deleted',decided_by=?,decided_at=?
		WHERE subject_id=? AND disposition='pending' AND EXISTS (SELECT 1 FROM users WHERE id=?)`,
		sql.NullInt64{Int64: actorID, Valid: actorID > 0}, NowTimestamp(), userID, userID); err != nil {
		return fmt.Errorf("delete user: close outstanding access reviews: %w", err)
	}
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
