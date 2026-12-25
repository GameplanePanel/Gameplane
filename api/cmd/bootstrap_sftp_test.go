package main

import (
	"context"
	"testing"
)

// A forced reset through bootstrap-admin removes the account's SFTP keys and
// SFTP password, as the dashboard password reset does.
func TestBootstrap_ForceRemovesSFTPCredentials(t *testing.T) {
	dsn := dsnIn(t)
	t.Setenv("GAMEPLANE_ADMIN_PASSWORD", "")
	if _, err := runBootstrap(t, dsn, "", "--username=admin", "--password=original-correct-horse"); err != nil {
		t.Fatalf("first bootstrap: %v", err)
	}
	s := mustOpen(t, dsn)
	ctx := context.Background()
	var uid int64
	if err := s.DB.QueryRowContext(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&uid); err != nil {
		t.Fatalf("admin id: %v", err)
	}
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO sftp_ssh_keys(id, user_id, name, public_key, fingerprint, created_at) VALUES (1, ?, 'planted', 'pk', 'fp', '2026-01-01T00:00:00Z')`, uid); err != nil {
		t.Fatalf("seed key: %v", err)
	}
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO sftp_passwords(user_id, hash, length, created_at) VALUES (?, 'h', 28, '2026-01-01T00:00:00Z')`, uid); err != nil {
		t.Fatalf("seed password: %v", err)
	}

	if _, err := runBootstrap(t, dsn, "", "--username=admin", "--password=fresh-rotation-secret", "--force"); err != nil {
		t.Fatalf("force bootstrap: %v", err)
	}

	for _, table := range []string{"sftp_ssh_keys", "sftp_passwords"} {
		var n int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("%s has %d rows after --force, want 0", table, n)
		}
	}
}
