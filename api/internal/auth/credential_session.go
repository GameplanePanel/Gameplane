package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// credentialAccount applies to queries joining users as u. An outstanding
// setup record never counts as activation, even with an inconsistent old
// credential or a cancelled link. Acceptance deletes the record atomically.
const credentialAccount = `u.suspended=0 AND NOT EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)`

// credentialEpoch pins a self-service credential write to the active account
// and the session that authorized it. A concurrent reset must never let an
// old browser request issue a credential at the new epoch.
func credentialEpoch(ctx context.Context, tx *sql.Tx, userID int64) (int64, error) {
	var epoch int64
	err := tx.QueryRowContext(ctx, "SELECT session_epoch FROM users u WHERE u.id=? AND "+credentialAccount, userID).Scan(&epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrCredentialSessionChanged
	}
	if err != nil {
		return 0, fmt.Errorf("read credential owner: %w", err)
	}
	user := UserFromContext(ctx)
	if user == nil {
		return epoch, nil
	}
	if user.ID != userID || user.sessionEpoch != epoch {
		return 0, ErrCredentialSessionChanged
	}
	if user.browserDigest != "" {
		var expires string
		err := tx.QueryRowContext(ctx, `SELECT expires_at FROM sessions WHERE user_id=? AND token=? AND session_epoch=?`,
			userID, user.browserDigest, epoch).Scan(&expires)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrCredentialSessionChanged
		}
		if err != nil {
			return 0, fmt.Errorf("check credential session: %w", err)
		}
		expiry, err := time.Parse(time.RFC3339, expires)
		if err != nil || !time.Now().Before(expiry) {
			return 0, ErrCredentialSessionChanged
		}
	}
	return epoch, nil
}
