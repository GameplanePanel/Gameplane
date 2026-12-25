package auth

import (
	"context"
	"testing"
)

// Deleting an account's SFTP credentials reports a failure at each step, so the
// password reset that calls it rolls back instead of leaving a key behind.
func TestDeleteSFTPCredentials_DatabaseFailuresSurface(t *testing.T) {
	for _, tc := range []struct{ name, stmt string }{
		{"keys", sftpDropKeys},
		{"password", sftpDropPwds},
		{"sessions", sftpDropSessions},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s, uid := sftpFault(ctx, t, tc.stmt)
			if err := s.DeleteSFTPCredentials(ctx, s.db.DB, uid); err == nil {
				t.Fatal("got nil error, want the database failure")
			}
		})
	}
}
