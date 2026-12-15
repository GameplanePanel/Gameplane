package db

import (
	"errors"
	"testing"
)

func TestInvitationIssuerMigration(t *testing.T) {
	store, err := Open(t.Context(), "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	invitationIssuerMigration(t, store)
}

func invitationIssuerMigration(t *testing.T, store *Store) {
	t.Helper()
	ctx := t.Context()
	migrateBefore(t, store, "042")
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatalf("seed invitation fixture: %v", err)
		}
	}
	count := func(where string, want int) {
		t.Helper()
		var got int
		if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM member_account_invitations WHERE "+where).Scan(&got); err != nil || got != want {
			t.Fatalf("invitation predicate %q matched %d, want %d: %v", where, got, want, err)
		}
	}
	exec(`INSERT INTO users(id,username) VALUES
		(1,'issuer'),(2,'recipient'),(3,'admin'),(4,'multiple'),(5,'missing-renewer'),(6,'missing-origin')`)
	exec(`INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,token_hash,expires_at,attempted_at,delivered)
		VALUES (2,1,'r','n','s','recipient@example.test',7,'server-link',4102444800,42,1)`)
	exec(`INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,primary_role,targets,token_hash,expires_at,attempted_at,delivered,token_issuer_id)
		VALUES (4,1,'','','','',2,'viewer','[]','panel-link',4102444801,53,0,3),
		       (5,1,'','','','',2,'operator','[]','missing-link',4102444802,54,1,999)`)
	want := 3
	if store.Driver == "sqlite" {
		// An older installation may have run without foreign-key enforcement.
		exec(`INSERT INTO member_account_invitations
			(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,token_hash,expires_at,token_issuer_id)
			VALUES (6,999,'r','n','s','','0','stale-issuer',4102444800,3)`)
		want++
	}
	// Force a failure after the table change. Both the previous data and the
	// migration marker must roll back before retrying the upgrade.
	exec("INSERT INTO schema_migrations(version,applied_at) VALUES ('999_future.sql','2026-01-01 00:00:00')")
	if err := store.Migrate(ctx); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("could not exercise rollback after invitation migration: %v", err)
	}
	count("token_hash IS NOT NULL", want)
	if applied, err := HasMigration(ctx, store.DB, "042_pending_invitation_issuer.sql"); err != nil || applied {
		t.Fatalf("failed upgrade recorded issuer migration: %v", err)
	}
	exec("DELETE FROM schema_migrations WHERE version='999_future.sql'")
	for i := 0; i < 2; i++ {
		if err := store.Migrate(ctx); err != nil {
			t.Fatalf("upgrade %d: %v", i, err)
		}
		count("1=1", want)
		count(`user_id=2 AND issuer_id=1 AND registration_uid='r' AND namespace_uid='n' AND server_uid='s'
			AND email='recipient@example.test' AND session_epoch=7 AND token_hash='server-link'
			AND expires_at=4102444800 AND attempted_at=42 AND delivered=1
			AND primary_role='@assigned-servers-only' AND targets IS NULL AND token_issuer_id IS NULL`, 1)
		count(`user_id=4 AND issuer_id=1 AND registration_uid='' AND namespace_uid='' AND server_uid=''
			AND email='' AND session_epoch=2 AND token_hash='panel-link' AND expires_at=4102444801
			AND attempted_at=53 AND delivered=0 AND primary_role='viewer' AND targets='[]' AND token_issuer_id=3`, 1)
		count(`user_id=5 AND issuer_id=1 AND targets='[]' AND primary_role='operator' AND session_epoch=2
			AND token_issuer_id IS NULL AND token_hash IS NULL AND expires_at=0 AND attempted_at=0 AND delivered=0`, 1)
		if store.Driver == "sqlite" {
			count(`user_id=6 AND issuer_id IS NULL AND token_hash IS NULL AND token_issuer_id IS NULL AND expires_at=0`, 1)
		}
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET token_hash='panel-link' WHERE user_id=2"); err == nil {
		t.Fatal("upgrade lost the unique token constraint")
	}
	if err := store.DeleteUser(ctx, 3); err != nil {
		t.Fatal(err)
	}
	count("user_id=4 AND issuer_id=1 AND token_hash IS NULL AND token_issuer_id IS NULL AND expires_at=0", 1)
	count("user_id=2 AND token_hash='server-link'", 1)
	if err := store.DeleteUser(ctx, 1); err != nil {
		t.Fatal(err)
	}
	count("issuer_id IS NULL AND token_hash IS NULL AND expires_at=0 AND attempted_at=0 AND delivered=0", want)
	if err := store.DeleteUser(ctx, 2); err != nil {
		t.Fatal(err)
	}
	count("1=1", want-1)
	count("user_id=2", 0)
}
