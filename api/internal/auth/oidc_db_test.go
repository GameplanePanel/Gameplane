package auth

import (
	"context"
	"strings"
	"testing"
)

// TestResolveOrLinkUser_FirstLoginCreatesUser exercises the
// "no existing link → create user + oidc_link" branch.
func TestResolveOrLinkUser_FirstLoginCreatesUser(t *testing.T) {
	store := newAuthDB(t)
	o := &OIDC{}
	o.AttachStore(store)

	u, outcome, err := o.resolveOrLinkUser(context.Background(), "https://idp", "sub-1", "alice@x", "Alice", "viewer", "none", false)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if u.Username != "alice@x" || u.Role != "viewer" {
		t.Fatalf("got %+v", u)
	}
	if outcome == nil || outcome.NewRole != "viewer" {
		t.Fatalf("outcome: %+v", outcome)
	}

	// Calling again must hit the existing-link path and return the same row.
	u2, outcome2, err := o.resolveOrLinkUser(context.Background(), "https://idp", "sub-1", "alice@x", "Alice", "viewer", "none", false)
	if err != nil {
		t.Fatalf("second: %v", err)
	}
	if u2.ID != u.ID {
		t.Fatalf("expected reuse, got new id %d vs %d", u2.ID, u.ID)
	}
	// Re-calling the same user with syncRole=false should not change the role.
	if outcome2.Applied != true || outcome2.NewRole != "viewer" {
		t.Fatalf("outcome2: %+v", outcome2)
	}
}

func TestLinkedOIDCAccountWithNullableProfile(t *testing.T) {
	store := newAuthDB(t)
	o := &OIDC{}
	o.AttachStore(store)
	ctx := t.Context()
	login := func(email, name string) *User {
		t.Helper()
		u, _, err := o.resolveOrLinkUser(ctx, "https://idp", "oidc-sub", email, name, "viewer", "none", false)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	first := login("", "")
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET display_name=NULL,email=NULL WHERE id=?", first.ID); err != nil {
		t.Fatal(err)
	}
	if next := login("", ""); next.ID != first.ID || next.DisplayName != "" || next.Email != "" {
		t.Fatalf("empty claims changed linked account: %+v", next)
	}
	if next := login("player@example.org", "Player"); next.ID != first.ID || next.DisplayName != "Player" || next.Email != "player@example.org" {
		t.Fatalf("profile refresh changed account or lost claims: %+v", next)
	}
}

// TestResolveOrLinkUser_FallsBackToSubWhenEmailEmpty covers the
// `if baseUsername == "" { baseUsername = sub }` branch.
func TestResolveOrLinkUser_FallsBackToSubWhenEmailEmpty(t *testing.T) {
	store := newAuthDB(t)
	o := &OIDC{}
	o.AttachStore(store)
	u, _, err := o.resolveOrLinkUser(context.Background(), "https://idp", "subsub", "", "Anon", "viewer", "none", false)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if u.Username != "subsub" {
		t.Fatalf("got %q", u.Username)
	}
}

// TestPickUniqueUsername_Disambiguates covers the "username collision
// → suffix with sub" branch.
func TestPickUniqueUsername_Disambiguates(t *testing.T) {
	store := newAuthDB(t)
	// Seed a local user with the same base username an OIDC sign-in
	// would default to.
	if _, err := store.DB.ExecContext(context.Background(),
		`INSERT INTO users(username, display_name, email, role) VALUES (?, ?, ?, 'admin')`,
		"alice@x", "Alice", "alice@x",
	); err != nil {
		t.Fatalf("seed: %v", err)
	}

	o := &OIDC{}
	o.AttachStore(store)
	u, _, err := o.resolveOrLinkUser(
		context.Background(), "https://idp", "subject-12345678ab", "alice@x", "Alice IdP", "viewer", "none", false,
	)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if u.Username == "alice@x" {
		t.Fatalf("expected suffixed username, got %q", u.Username)
	}
	if !strings.Contains(u.Username, "subject-") {
		t.Fatalf("expected suffix containing sub fragment, got %q", u.Username)
	}
}

// TestPickUniqueUsername_ShortSubKeepsAll covers the "len(suffix)<=8 →
// no truncation" branch.
func TestPickUniqueUsername_ShortSubKeepsAll(t *testing.T) {
	store := newAuthDB(t)
	if _, err := store.DB.ExecContext(context.Background(),
		`INSERT INTO users(username, display_name, email, role) VALUES (?, ?, ?, 'admin')`,
		"x", "X", "x",
	); err != nil {
		t.Fatalf("seed: %v", err)
	}
	o := &OIDC{}
	o.AttachStore(store)
	u, _, err := o.resolveOrLinkUser(context.Background(), "https://idp", "abc", "x", "X", "viewer", "none", false)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if !strings.Contains(u.Username, "abc") {
		t.Fatalf("expected full sub in username, got %q", u.Username)
	}
}

// TestResolveOrLinkUser_DeletedUserIsProvisionedAgain covers account
// removal for SSO users: once the user is deleted, the same IdP subject
// logging in again is provisioned as a fresh user.
func TestResolveOrLinkUser_DeletedUserIsProvisionedAgain(t *testing.T) {
	store := newAuthDB(t)
	o := &OIDC{}
	o.AttachStore(store)
	ctx := context.Background()

	first, _, err := o.resolveOrLinkUser(ctx, "https://idp", "sub-returning", "returning@x", "Returning", "viewer", "none", false)
	if err != nil {
		t.Fatalf("first login: %v", err)
	}
	if err := store.DeleteUser(ctx, first.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	second, outcome, err := o.resolveOrLinkUser(ctx, "https://idp", "sub-returning", "returning@x", "Returning", "viewer", "none", false)
	if err != nil {
		t.Fatalf("login after delete: %v", err)
	}
	if second.ID == first.ID {
		t.Fatalf("login after delete reused deleted user id %d", first.ID)
	}
	if outcome == nil || outcome.PreviousRole != "new_user" {
		t.Fatalf("login after delete outcome = %+v, want a first-login outcome", outcome)
	}
	var links int
	if err := store.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM oidc_links WHERE issuer = ? AND subject = ? AND user_id = ?`,
		"https://idp", "sub-returning", second.ID).Scan(&links); err != nil {
		t.Fatalf("count links: %v", err)
	}
	if links != 1 {
		t.Fatalf("oidc links for the new user = %d, want 1", links)
	}
}
