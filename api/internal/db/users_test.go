package db

import (
	"context"
	"errors"
	"testing"
	"time"
)

// seedAccountRows gives userID one row in every table tied to an account and
// one active share link, and returns that link's raw token.
func seedAccountRows(t *testing.T, s *Store, userID int64, tag string) string {
	t.Helper()
	ctx := context.Background()
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO oidc_links(user_id, issuer, subject, email) VALUES (?, ?, ?, ?)`,
			[]any{userID, "https://idp.example", "sub-" + tag, tag + "@example.com"}},
		{`INSERT INTO user_preferences(user_id) VALUES (?)`, []any{userID}},
		{`INSERT INTO sessions(token, user_id, csrf_token, expires_at) VALUES (?, ?, ?, ?)`,
			[]any{"session-" + tag, userID, "csrf-" + tag, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}},
		{`INSERT INTO api_tokens(token, user_id, name) VALUES (?, ?, ?)`, []any{"api-token-" + tag, userID, tag}},
		{`INSERT INTO user_role_bindings(user_id, role_name, cluster, namespace) VALUES (?, 'viewer', 'local', '*')`, []any{userID}},
	} {
		if _, err := s.DB.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed %q: %v", stmt.sql, err)
		}
	}
	token, _, err := s.CreateShareLink(ctx, "local", "default", "server-"+tag, userID, false, nil)
	if err != nil {
		t.Fatalf("seed share link: %v", err)
	}
	return token
}

// accountRowCount counts userID's rows across the tables tied to an account.
func accountRowCount(t *testing.T, s *Store, userID int64) int {
	t.Helper()
	total := 0
	for _, q := range []string{
		`SELECT COUNT(*) FROM users WHERE id = ?`,
		`SELECT COUNT(*) FROM oidc_links WHERE user_id = ?`,
		`SELECT COUNT(*) FROM user_preferences WHERE user_id = ?`,
		`SELECT COUNT(*) FROM sessions WHERE user_id = ?`,
		`SELECT COUNT(*) FROM api_tokens WHERE user_id = ?`,
		`SELECT COUNT(*) FROM user_role_bindings WHERE user_id = ?`,
	} {
		var n int
		if err := s.DB.QueryRowContext(context.Background(), q, userID).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		total += n
	}
	return total
}

func TestDeleteUser_RemovesAccountRowsAndRevokesShareLinks(t *testing.T) {
	s := newShareLinksStore(t)
	ctx := context.Background()
	gone := insertTestUser(t, s, "leaving")
	kept := insertTestUser(t, s, "staying")
	goneToken := seedAccountRows(t, s, gone, "leaving")
	keptToken := seedAccountRows(t, s, kept, "staying")

	if err := s.DeleteUser(ctx, gone); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	if n := accountRowCount(t, s, gone); n != 0 {
		t.Errorf("deleted user still has %d account rows", n)
	}
	if _, err := s.LookupShareLink(ctx, goneToken); !errors.Is(err, ErrShareLinkInvalid) {
		t.Errorf("deleted user's share link: got %v, want ErrShareLinkInvalid", err)
	}
	var revoked int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM share_links WHERE created_by = ? AND revoked_at IS NOT NULL`, gone).Scan(&revoked); err != nil {
		t.Fatalf("count revoked links: %v", err)
	}
	if revoked != 1 {
		t.Errorf("revoked share links for deleted user = %d, want 1 (revoked, not deleted)", revoked)
	}

	// Another account's rows and links are untouched.
	if n := accountRowCount(t, s, kept); n != 6 {
		t.Errorf("other user's account rows = %d, want 6", n)
	}
	if _, err := s.LookupShareLink(ctx, keptToken); err != nil {
		t.Errorf("other user's share link no longer resolves: %v", err)
	}
}

func TestDeleteUser_UnknownIDIsNoOp(t *testing.T) {
	s := newShareLinksStore(t)
	if err := s.DeleteUser(context.Background(), 424242); err != nil {
		t.Fatalf("DeleteUser(unknown): %v", err)
	}
}

func TestDeleteUser_RemovesUserBlocksAndPreviewReceipts(t *testing.T) {
	ctx := t.Context()
	s := newShareLinksStore(t)
	gone := insertTestUser(t, s, "deleted-blocked-person")
	kept := insertTestUser(t, s, "other-blocked-person")
	for _, row := range []struct {
		name string
		id   int64
	}{{"deleted", gone}, {"kept", kept}} {
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace)
			VALUES (?, 'supplemental', ?, 'local', '*')`, row.name, row.id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
			VALUES (?,?,'local','reg','games','ns','server.view','[]')`, row.name, row.id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO workload_preview_receipts(token,actor_id,proposal,reviewed,expires_at)
			VALUES (?,?,'{}','{}',0)`, row.name, row.id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace,disposition,decided_by,decided_at,evidence)
		VALUES ('resolved','collaborator',?,'local','games','keep-removed',?,'previous','{"serverUid":"old"}')`, gone, kept); err != nil {
		t.Fatal(err)
	}
	tx, err := s.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserAsTx(ctx, tx, gone, kept); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM access_reset_review WHERE subject_id=? AND disposition='pending'", gone).Scan(&n); err != nil || n != 1 {
		t.Fatalf("deletion rollback changed review: %d %v", n, err)
	}
	if err := s.DeleteUser(ctx, gone); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM access_reset_review WHERE subject_id=? AND disposition='pending'`,
		"SELECT COUNT(*) FROM access_blocks WHERE subject_user=?", "SELECT COUNT(*) FROM workload_preview_receipts WHERE actor_id=?"} {
		for _, check := range []struct {
			id   int64
			want int
		}{{gone, 0}, {kept, 1}} {
			var count int
			if err := s.DB.QueryRowContext(ctx, query, check.id).Scan(&count); err != nil || count != check.want {
				t.Fatalf("%s for %d returned %d, %v, want %d", query, check.id, count, err, check.want)
			}
		}
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_reset_review WHERE subject_id=? AND
		((id='deleted' AND disposition='account-deleted' AND decided_by IS NULL AND decided_at<>'') OR
		(id='resolved' AND disposition='keep-removed' AND decided_by=? AND decided_at='previous' AND evidence='{"serverUid":"old"}'))`, gone, kept).Scan(&n); err != nil || n != 2 {
		t.Fatalf("missing deletion closure or changed prior decision: %d %v", n, err)
	}
}

func TestDeleteUser_RemovesReceivedAndInvalidatesIssuedMemberInvitations(t *testing.T) {
	ctx := t.Context()
	s := newShareLinksStore(t)
	gone := insertTestUser(t, s, "deleted-member")
	recipient := insertTestUser(t, s, "recipient")
	issuer := insertTestUser(t, s, "issuer")
	unrelated := insertTestUser(t, s, "unrelated-member")
	renewed := insertTestUser(t, s, "renewed-account")

	invitations := []struct{ recipient, issuer int64 }{
		{recipient: gone, issuer: issuer},
		{recipient: recipient, issuer: gone},
		{recipient: unrelated, issuer: issuer},
	}
	for _, invite := range invitations {
		if _, err := s.DB.ExecContext(ctx, `INSERT INTO member_account_invitations
			(user_id, issuer_id, registration_uid, namespace_uid, server_uid, email, session_epoch)
			VALUES (?, ?, 'registration', 'namespace', 'server', '', 0)`, invite.recipient, invite.issuer); err != nil {
			t.Fatalf("seed invitation: %v", err)
		}
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO member_account_invitations
		(user_id, issuer_id, registration_uid, namespace_uid, server_uid, email, session_epoch, primary_role, targets, token_issuer_id)
		VALUES (?, ?, '', '', '', '', 0, 'viewer', '[]', ?)`, renewed, issuer, gone); err != nil {
		t.Fatalf("seed general invitation renewed by deleted account: %v", err)
	}
	if _, err := s.DB.ExecContext(ctx, `UPDATE member_account_invitations
		SET token_hash='digest-'||user_id,expires_at=4102444800,attempted_at=31,delivered=1`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, gone); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	var affected int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_account_invitations
		WHERE user_id = ? OR issuer_id = ? OR token_issuer_id = ?`, gone, gone, gone).Scan(&affected); err != nil {
		t.Fatalf("count invitations linked to deleted user: %v", err)
	}
	if affected != 0 {
		t.Errorf("invitations linked to deleted user = %d, want 0", affected)
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_account_invitations
		WHERE ((user_id=? AND issuer_id IS NULL) OR (user_id=? AND issuer_id=?))
		AND token_hash IS NULL AND expires_at=0 AND attempted_at=0 AND delivered=0 AND token_issuer_id IS NULL`,
		recipient, renewed, issuer).Scan(&affected); err != nil || affected != 2 {
		t.Fatalf("pending invitation records retained = %d, want 2: %v", affected, err)
	}
	var kept int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM member_account_invitations
		WHERE user_id = ? AND issuer_id = ? AND token_hash IS NOT NULL AND delivered=1 AND expires_at=4102444800`, unrelated, issuer).Scan(&kept); err != nil {
		t.Fatalf("count unrelated invitation: %v", err)
	}
	if kept != 1 {
		t.Errorf("unrelated invitations = %d, want 1", kept)
	}
}

func TestMigrate_AccountCleanupClearsRowsOfRemovedUsers(t *testing.T) {
	s := newShareLinksStore(t)
	ctx := context.Background()
	gone := insertTestUser(t, s, "removed-earlier")
	kept := insertTestUser(t, s, "still-here")
	goneToken := seedAccountRows(t, s, gone, "removed-earlier")
	keptToken := seedAccountRows(t, s, kept, "still-here")

	// A user row removed on its own, the way user deletes worked before
	// DeleteUser, leaves its other rows behind.
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, gone); err != nil {
		t.Fatalf("delete users row: %v", err)
	}

	// Run the cleanup migration again over that state.
	const name = "012_account_removal_cleanup.sql"
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version = ?`, name); err != nil {
		t.Fatalf("unmark migration: %v", err)
	}
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if n := accountRowCount(t, s, gone); n != 0 {
		t.Errorf("removed user still has %d account rows after cleanup", n)
	}
	if _, err := s.LookupShareLink(ctx, goneToken); !errors.Is(err, ErrShareLinkInvalid) {
		t.Errorf("removed user's share link after cleanup: got %v, want ErrShareLinkInvalid", err)
	}
	links, err := s.ListShareLinks(ctx, "local", "default", "server-removed-earlier")
	if err != nil {
		t.Fatalf("list share links: %v", err)
	}
	if len(links) != 1 || links[0].RevokedAt == nil {
		t.Errorf("removed user's share link should be kept and revoked, got %+v", links)
	}

	if n := accountRowCount(t, s, kept); n != 6 {
		t.Errorf("other user's account rows = %d, want 6", n)
	}
	if _, err := s.LookupShareLink(ctx, keptToken); err != nil {
		t.Errorf("other user's share link no longer resolves: %v", err)
	}
}
