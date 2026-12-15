package auth

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// VerifiedSFTPLogin records exactly which key or password was verified,
// without retaining a plaintext password or a reusable password hash.
type VerifiedSFTPLogin struct {
	userID, epoch int64
	keyID         int64
	marker        string
}

// VerifySFTPLogin checks the credential, then loads permissions for target
// discovery. A key and the supplied login name must resolve to one account.
func (s *SessionStore) VerifySFTPLogin(ctx context.Context, username, password, publicKey string) (*User, VerifiedSFTPLogin, error) {
	var verified VerifiedSFTPLogin
	if (password == "") == (publicKey == "") {
		return nil, VerifiedSFTPLogin{}, errSessionInvalid
	}
	if password != "" {
		checked, ok, err := s.verifySFTPPassword(ctx, username, password)
		if err != nil {
			return nil, VerifiedSFTPLogin{}, fmt.Errorf("check sftp login password: %w", err)
		}
		if !ok {
			return nil, VerifiedSFTPLogin{}, errSessionInvalid
		}
		verified = checked
	} else {
		fingerprint, err := SFTPFingerprintForLogin(publicKey)
		if err != nil {
			return nil, VerifiedSFTPLogin{}, fmt.Errorf("parse sftp login key: %w", err)
		}
		err = s.db.DB.QueryRowContext(ctx, `SELECT u.id,u.session_epoch,k.id FROM users u
			JOIN sftp_ssh_keys k ON k.user_id=u.id WHERE u.username=? AND k.fingerprint=? AND `+activeAccountSQL,
			username, fingerprint).Scan(&verified.userID, &verified.epoch, &verified.keyID)
		if err != nil {
			return nil, VerifiedSFTPLogin{}, fmt.Errorf("read sftp login key: %w", err)
		}
		verified.marker = fingerprint
	}
	user, epoch, err := s.SFTPUserByName(ctx, username)
	if err != nil {
		return nil, VerifiedSFTPLogin{}, fmt.Errorf("load verified sftp account: %w", err)
	}
	if user.ID != verified.userID || epoch != verified.epoch {
		return nil, VerifiedSFTPLogin{}, errSessionInvalid
	}
	return user, verified, nil
}

// currentCredential runs under the same lock as key/password removal and
// rotation. Verification and remote target discovery run outside that lock.
func (v VerifiedSFTPLogin) currentCredential(ctx context.Context, tx *sql.Tx) (string, error) {
	if v.keyID != 0 {
		var one int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM users u JOIN sftp_ssh_keys k ON k.user_id=u.id
			WHERE u.id=? AND u.session_epoch=? AND k.id=? AND k.fingerprint=? AND `+activeAccountSQL,
			v.userID, v.epoch, v.keyID, v.marker).Scan(&one)
		if err != nil {
			return "", fmt.Errorf("recheck sftp login key: %w", err)
		}
		return fmt.Sprintf("key:%d", v.keyID), nil
	}
	var hash string
	err := tx.QueryRowContext(ctx, `SELECT p.hash FROM users u JOIN sftp_passwords p ON p.user_id=u.id
		WHERE u.id=? AND u.session_epoch=? AND `+activeAccountSQL, v.userID, v.epoch).Scan(&hash)
	if err != nil {
		return "", fmt.Errorf("recheck sftp login password: %w", err)
	}
	if sessionDigest(hash) != v.marker {
		return "", errSessionInvalid
	}
	return sftpCredentialPassword, nil
}

// IssueSFTPLoginSession commits only if the verified account, credential,
// selected target and service token remain active on this registration.
func (s *SessionStore) IssueSFTPLoginSession(ctx context.Context, v VerifiedSFTPLogin, target SFTPPolicyCheck) (string, time.Time, error) {
	caller, ok := SFTPCallerFromContext(ctx)
	if !ok || caller.ServiceTokenID <= 0 || caller.SessionID != 0 || v.userID <= 0 || v.marker == "" {
		return "", time.Time{}, errSessionInvalid
	}
	uid, err := s.sftpGeneration(ctx, caller.Cluster)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("resolve sftp login registration: %w", err)
	}
	tx, err := s.db.BeginUserManagement(ctx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("begin sftp login issuance: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := verifySFTPService(ctx, tx, caller.Cluster, uid); err != nil {
		return "", time.Time{}, fmt.Errorf("authorize sftp service for login: %w", err)
	}
	credential, err := v.currentCredential(ctx, tx)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("authorize sftp login issuance: %w", err)
	}
	if target != nil {
		if err := target(ctx, tx, v.userID, caller.Cluster, uid); err != nil {
			return "", time.Time{}, fmt.Errorf("authorize sftp login target: %w", err)
		}
	}
	token := newSFTPToken(SFTPSessionTokenPrefix)
	session := SFTPSession{UserID: v.userID, Cluster: caller.Cluster, Credential: credential, SessionEpoch: v.epoch, ExpiresAt: time.Now().Add(sftpSessionTTL)}
	if _, err := insertSFTPSession(ctx, tx, session, sessionDigest(token), uid, caller.ServiceTokenID); err != nil {
		return "", time.Time{}, fmt.Errorf("issue verified sftp login session: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return "", time.Time{}, fmt.Errorf("commit sftp login issuance: %w", err)
	}
	s.TouchSFTPCredential(ctx, v.userID, credential)
	return token, session.ExpiresAt, nil
}
