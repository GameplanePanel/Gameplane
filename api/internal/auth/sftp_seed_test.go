package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// sftpSeedCount returns how many rows of sftp_service_tokens hold the digest of raw.
func sftpSeedCount(t *testing.T, s *SessionStore, raw string) int {
	t.Helper()
	var n int
	if err := s.db.DB.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM sftp_service_tokens WHERE digest = ?`, sessionDigest(raw)).Scan(&n); err != nil {
		t.Fatalf("count seeded token rows: %v", err)
	}
	return n
}

func TestSeedSFTPServiceToken_IdempotentAndAuthenticates(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(newAuthDB(t))
	raw := SFTPServicePrefix + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0U1v"
	if !validSFTPToken(raw, SFTPServicePrefix) {
		t.Fatalf("fixture token %q is not well formed", raw)
	}

	for i := 0; i < 2; i++ {
		if err := s.SeedSFTPServiceToken(ctx, "local", raw); err != nil {
			t.Fatalf("SeedSFTPServiceToken pass %d: %v", i+1, err)
		}
	}
	if n := sftpSeedCount(t, s, raw); n != 1 {
		t.Fatalf("stored rows = %d, want 1 after two seeds", n)
	}
	id, cluster, err := s.AuthenticateSFTPService(ctx, raw)
	if err != nil {
		t.Fatalf("AuthenticateSFTPService after seed: %v", err)
	}
	if id == 0 || cluster != "local" {
		t.Fatalf("authenticated as id=%d cluster=%q, want non-zero id in local", id, cluster)
	}
}

func TestSeedSFTPServiceToken_RejectsMalformed(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(newAuthDB(t))
	const body = "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0U1v"
	for i, raw := range []string{"", "gpsftp_" + body, SFTPServicePrefix + "short",
		SFTPServicePrefix + body[:42] + "\n", SFTPServicePrefix + "=" + body[1:],
		SFTPServicePrefix + body[:22] + "/" + body[23:]} {
		err := s.SeedSFTPServiceToken(ctx, "local", raw)
		if !errors.Is(err, errSFTPSeedFormat) {
			t.Fatalf("malformed seed case %d: got %v, want errSFTPSeedFormat", i, err)
		}
	}
	var total int
	if err := s.db.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sftp_service_tokens`).Scan(&total); err != nil {
		t.Fatalf("count tokens: %v", err)
	}
	if total != 0 {
		t.Fatalf("malformed seeds stored %d rows, want 0", total)
	}
}

func TestSeedSFTPServiceToken_RevokedStaysRevoked(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(newAuthDB(t))
	raw := SFTPServicePrefix + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0U1v"
	if err := s.SeedSFTPServiceToken(ctx, "local", raw); err != nil {
		t.Fatalf("seed: %v", err)
	}
	var id int64
	if err := s.db.DB.QueryRowContext(ctx,
		`SELECT id FROM sftp_service_tokens WHERE digest = ?`, sessionDigest(raw)).Scan(&id); err != nil {
		t.Fatalf("find seeded row: %v", err)
	}
	if err := s.RevokeSFTPServiceToken(ctx, "local", id); err != nil {
		t.Fatalf("RevokeSFTPServiceToken: %v", err)
	}

	// A restart re-runs the seed with the same chart token: it must not resurrect it.
	if err := s.SeedSFTPServiceToken(ctx, "local", raw); err != nil {
		t.Fatalf("re-seed after revoke: %v", err)
	}
	if _, _, err := s.AuthenticateSFTPService(ctx, raw); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("revoked seeded token authenticated, err = %v", err)
	}
	if n := sftpSeedCount(t, s, raw); n != 1 {
		t.Fatalf("stored rows = %d, want 1", n)
	}
}

func TestSeedSFTPServiceToken_AtLimitLogsAndContinues(t *testing.T) {
	ctx := context.Background()
	s := NewSessionStore(newAuthDB(t))
	for i := 0; i < SFTPMaxActiveServiceTokens; i++ {
		if _, _, err := s.CreateSFTPServiceToken(ctx, "local"); err != nil {
			t.Fatalf("create token %d: %v", i+1, err)
		}
	}
	raw := SFTPServicePrefix + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8S9t0U1v"
	if err := s.SeedSFTPServiceToken(ctx, "local", raw); err != nil {
		t.Fatalf("seed at the limit must not fail startup, got %v", err)
	}
	if _, _, err := s.AuthenticateSFTPService(ctx, raw); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("token stored past the limit, authenticate err = %v", err)
	}
}

func TestSFTPServiceTokenRevocationsSurviveCleanup(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	s := NewSessionStore(store)
	old, current := newSFTPToken(SFTPServicePrefix), newSFTPToken(SFTPServicePrefix)
	manual, raw, err := s.CreateSFTPServiceToken(ctx, "local")
	if err != nil {
		t.Fatal(err)
	}
	for _, seed := range []string{old, current} {
		if err := s.SeedSFTPServiceToken(ctx, "local", seed); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.RevokeSFTPServiceToken(ctx, "local", manual.ID); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListSFTPServiceTokens(ctx, "local"); err != nil || len(rows) != 3 {
		t.Fatalf("recent service token history: %d rows, %v", len(rows), err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE sftp_service_tokens SET revoked_at='2000-01-01T00:00:00Z' WHERE revoked_at IS NOT NULL`); err != nil {
		t.Fatal(err)
	}

	s.gcOnce(ctx)
	s = NewSessionStore(store)
	for _, retired := range []string{old, raw} {
		if err := s.SeedSFTPServiceToken(ctx, "local", retired); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.AuthenticateSFTPService(ctx, retired); !errors.Is(err, sql.ErrNoRows) {
			t.Fatalf("retired token after restart: %v", err)
		}
		if n := sftpSeedCount(t, s, retired); n != 1 {
			t.Fatalf("retained revocations = %d, want 1", n)
		}
	}
	id, _, err := s.AuthenticateSFTPService(ctx, current)
	if err != nil {
		t.Fatalf("restart with retired Secret displaced live seed: %v", err)
	}
	if rows, err := s.ListSFTPServiceTokens(ctx, "local"); err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("service token history after cleanup: %d rows, %v", len(rows), err)
	}
}

func TestSFTPSeedRegistrationAndActiveLimit(t *testing.T) {
	s := NewSessionStore(newAuthDB(t))
	ctx := t.Context()
	seed := newSFTPToken(SFTPServicePrefix)
	// Before the registration migration the chart seed had no UID.
	if err := s.SeedSFTPServiceToken(ctx, "local", seed); err != nil {
		t.Fatal(err)
	}
	original, _, err := s.AuthenticateSFTPService(ctx, seed)
	if err != nil {
		t.Fatal(err)
	}
	generation := &sftpGenerationFixture{"current"}
	s.SetWorkloadPolicy(generation, func(string, bool) bool { return false })
	var last SFTPServiceToken
	for range SFTPMaxActiveServiceTokens {
		last, _, err = s.CreateSFTPServiceToken(ctx, "local")
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SeedSFTPServiceToken(ctx, "local", seed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateSFTPService(ctx, seed); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("seed at active limit: %v", err)
	}
	if err := s.RevokeSFTPServiceToken(ctx, "local", last.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedSFTPServiceToken(ctx, "local", seed); err != nil {
		t.Fatal(err)
	}
	if id, _, err := s.AuthenticateSFTPService(ctx, seed); err != nil || id != original {
		t.Fatalf("enrolling original seed after freeing a slot: %v", err)
	}

	generation.uid = "replacement"
	if err := s.SeedSFTPServiceToken(ctx, "local", seed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateSFTPService(ctx, seed); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("enrolled seed from a different registration: %v", err)
	}
	if err := s.SeedSFTPServiceToken(ctx, "local", newSFTPToken(SFTPServicePrefix)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sftp_service_tokens WHERE id=?
		AND registration_uid='current' AND revoked_at IS NULL`, original).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replacement changed the retired registration: %d, %v", count, err)
	}
}
