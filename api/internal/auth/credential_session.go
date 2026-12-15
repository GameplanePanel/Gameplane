package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// activeAccountSQL applies to queries joining users as u. An outstanding
// setup record never counts as activation, even with an inconsistent old
// credential or a cancelled link. Acceptance deletes the record atomically.
const activeAccountSQL = `u.suspended=0 AND NOT EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)`

// credentialEpoch pins a self-service credential write to the active account
// and the session that authorized it. A concurrent reset must never let an
// old browser request issue a credential at the new epoch.
func credentialEpoch(ctx context.Context, tx *sql.Tx, userID int64) (int64, error) {
	user := UserFromContext(ctx)
	_, token := MCPTokenFromContext(ctx)
	_, sftp := SFTPCallerFromContext(ctx)
	if token || sftp || user != nil && user.mcpDigest != "" {
		return 0, ErrCredentialSessionChanged
	}
	epoch, _, err := credentialAccount(ctx, tx, userID)
	return epoch, err
}

// WorkloadCredentialRole verifies the original credential under the same SQL
// snapshot as a policy or workload operation and returns the current role.
// MCP credentials still require a read-only projection in the caller.
func WorkloadCredentialRole(ctx context.Context, q db.Reader) (string, error) {
	user := UserFromContext(ctx)
	if user == nil {
		return "", ErrCredentialSessionChanged
	}
	if _, sftp := SFTPCallerFromContext(ctx); sftp {
		return "", ErrCredentialSessionChanged
	}
	epoch, role, err := credentialAccount(ctx, q, user.ID)
	if err != nil {
		return "", err
	}
	id, mcp := MCPTokenFromContext(ctx)
	if mcp != (user.mcpDigest != "") || mcp && (id <= 0 || user.browserDigest != "") {
		return "", ErrCredentialSessionChanged
	}
	if mcp {
		row := q.QueryRowContext(ctx, `SELECT expires_at FROM mcp_tokens
			WHERE id=? AND user_id=? AND digest=? AND session_epoch=? AND revoked_at IS NULL`, id, user.ID, user.mcpDigest, epoch)
		if err := checkCredentialExpiration(row); err != nil {
			return "", err
		}
	}
	return role, nil
}

func credentialAccount(ctx context.Context, q db.Reader, userID int64) (int64, string, error) {
	var epoch int64
	var role string
	err := q.QueryRowContext(ctx, "SELECT session_epoch,role FROM users u WHERE u.id=? AND "+activeAccountSQL, userID).Scan(&epoch, &role)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrCredentialSessionChanged
	}
	if err != nil {
		return 0, "", fmt.Errorf("read credential owner: %w", err)
	}
	user := UserFromContext(ctx)
	if user == nil {
		return epoch, role, nil
	}
	if user.ID != userID || user.sessionEpoch != epoch {
		return 0, "", ErrCredentialSessionChanged
	}
	if user.browserDigest != "" {
		row := q.QueryRowContext(ctx, `SELECT expires_at FROM sessions WHERE user_id=? AND token=? AND session_epoch=?`,
			userID, user.browserDigest, epoch)
		if err := checkCredentialExpiration(row); err != nil {
			return 0, "", err
		}
	}
	return epoch, role, nil
}

func checkCredentialExpiration(row *sql.Row) error {
	var expires string
	err := row.Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrCredentialSessionChanged
	}
	if err != nil {
		return fmt.Errorf("check credential expiration: %w", err)
	}
	expiry, err := time.Parse(time.RFC3339, expires)
	if err != nil || !time.Now().Before(expiry) {
		return ErrCredentialSessionChanged
	}
	return nil
}
