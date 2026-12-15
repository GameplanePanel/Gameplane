package auth

import (
	"testing"
	"time"
)

func TestOIDCProfileFailureStillCommitsRoleSync(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	o := &OIDC{}
	o.AttachStore(store)
	user, _, err := o.resolveOrLinkUser(ctx, "test", "subject", "old@example.com", "Old", "viewer", "none", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `CREATE TRIGGER reject_link_email BEFORE UPDATE OF email ON oidc_links
		BEGIN SELECT RAISE(ABORT, 'profile update failed'); END`); err != nil {
		t.Fatal(err)
	}
	got, outcome, err := o.resolveOrLinkUser(ctx, "test", "subject", "new@example.com", "New", "admin", "admins", true)
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Applied || got.Role != "admin" || got.Email != user.Email || got.DisplayName != user.DisplayName {
		t.Fatalf("user=%+v outcome=%+v", got, outcome)
	}
	var email, displayName, role string
	if err := store.DB.QueryRowContext(ctx, `SELECT email, display_name, role FROM users WHERE id = ?`, user.ID).
		Scan(&email, &displayName, &role); err != nil {
		t.Fatal(err)
	}
	if email != user.Email || displayName != user.DisplayName || role != "admin" {
		t.Fatalf("stored email=%q display name=%q role=%q", email, displayName, role)
	}
}

func TestOIDCResyncWaitsForConcurrentUserManagement(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	store.HelmOIDCIssuer = "https://login.example"
	o := &OIDC{}
	o.AttachStore(store)
	p := oidcProfile{Sub: "subject", Email: "admin@example.com", Name: "Admin"}
	user, _, err := o.applySignIn(ctx, store.HelmOIDCIssuer, p, Decision{Role: "admin"}, true)
	if err != nil {
		t.Fatal(err)
	}
	seedUser(t, store, "other-admin", "other-admin-password", "admin")
	var backup int64
	if err := store.DB.QueryRowContext(ctx, "SELECT id FROM users WHERE username='other-admin'").Scan(&backup); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, backup, "local", "admin"); err != nil {
		t.Fatal(err)
	}
	if n, err := store.UsablePrimaryAdminCount(ctx, store.DB); err != nil || n != 2 {
		t.Fatalf("expected two usable administrators before resync: %d %v", n, err)
	}

	// A manual management operation owns the guard while it removes the
	// other administrator. OIDC must wait before changing the binding.
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	type result struct {
		outcome *RoleAssignmentOutcome
		err     error
	}
	started := make(chan struct{})
	done := make(chan result, 1)
	go func() {
		close(started)
		_, outcome, err := o.applySignIn(ctx, store.HelmOIDCIssuer, p, Decision{Role: "viewer"}, true)
		done <- result{outcome, err}
	}()
	<-started
	select {
	case got := <-done:
		t.Fatalf("resync completed while user management was locked: outcome=%+v err=%v", got.outcome, got.err)
	case <-time.After(100 * time.Millisecond):
		// Bound this negative assertion; do not release the guard early.
	}
	if err := store.DeleteUserTx(ctx, tx, backup); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		if !got.outcome.Applied {
			t.Fatal("OIDC failed to apply the verified demotion of the final admin")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("resync did not finish after releasing the management guard")
	}
	count, err := store.UserManagerCount(ctx)
	if err != nil || count != 0 {
		t.Fatalf("manager count=%d err=%v, want zero after authoritative demotion", count, err)
	}
	var binding string
	if err := store.DB.QueryRowContext(ctx, "SELECT role_name FROM user_role_bindings WHERE user_id=? AND binding_kind='primary'", user.ID).Scan(&binding); err != nil || binding != "viewer" {
		t.Fatalf("binding after management race: %q, %v", binding, err)
	}
}
