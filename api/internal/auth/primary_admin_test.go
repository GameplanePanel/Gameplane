package auth

import (
	"testing"
)

func TestPrimaryAdminSessionAndMCPTrackOIDC(t *testing.T) {
	store := newAuthDB(t)
	sessions := NewSessionStore(store)
	oidc := &OIDC{db: store}
	ctx := t.Context()
	identity := oidcProfile{Sub: "alex", Name: "Alex", Email: "alex@example.test"}
	u, decision, err := oidc.applySignIn(ctx, "https://id.example", identity, Decision{Role: "admin"}, true)
	if err != nil || !decision.Applied {
		t.Fatalf("initial sign-in: %+v, %v", decision, err)
	}
	token, _, err := sessions.Create(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, mcp, err := sessions.CreateMCPToken(ctx, u.ID, "inventory", 7)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		cookieUser, _, err := sessions.lookup(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		tokenUser, _, err := sessions.lookupMCPToken(ctx, mcp)
		if err != nil {
			t.Fatal(err)
		}
		for _, actor := range []*User{cookieUser, tokenUser} {
			if got := actor.IsPrimaryAdmin(); got != want {
				t.Fatalf("primary admin=%t, want %t", got, want)
			}
			if actor.Can("config:manage", false, "", "") != want || actor.Can("servers:write", true, "registered-after-login", "games") != want || actor.CanDiscoverCluster("registered-after-login") != want {
				t.Fatalf("stale panel or remote authority: %+v", actor.Perms)
			}
			if !actor.Can("servers:read", true, "local", "games") {
				t.Fatal("lost independently retained primary read")
			}
		}
	}
	check(true)
	if _, decision, err = oidc.applySignIn(ctx, "https://id.example", identity, Decision{Role: "viewer"}, true); err != nil || !decision.Applied {
		t.Fatalf("IdP demotion: %+v, %v", decision, err)
	}
	check(false)
}

func TestPrimaryAdminRequiresMatchingProtectedBinding(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	seedUser(t, store, "alex", "pw", "admin")
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid)
		VALUES (1,'admin','remote','*','workload','remote-uid')`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace) VALUES (1,'admin','local','*')`); err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		perms, err := LoadPrimaryPerms(ctx, store.DB, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got := (&User{Role: "admin", Perms: perms}).IsPrimaryAdmin(); got != want {
			t.Fatalf("primary admin=%t, want %t", got, want)
		}
	}
	check(false)
	if err := store.SetClusterRoleBinding(ctx, nil, 1, "local", "admin"); err != nil {
		t.Fatal(err)
	}
	check(true)
	if _, err := store.DB.ExecContext(ctx, `UPDATE roles SET builtin=0 WHERE name='admin'`); err != nil {
		t.Fatal(err)
	}
	check(false)
	if _, err := store.DB.ExecContext(ctx, `UPDATE roles SET builtin=1 WHERE name='admin'`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE users SET role='viewer' WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestSuspensionStopsOIDCSynchronization(t *testing.T) {
	store := newAuthDB(t)
	o := &OIDC{db: store}
	ctx := t.Context()
	profile := oidcProfile{Sub: "subject", Email: "alex@example.test", Name: "Alex"}
	u, _, err := o.applySignIn(ctx, "https://id.example", profile, Decision{Role: "viewer"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", u.ID); err != nil {
		t.Fatal(err)
	}
	for _, mapping := range []bool{true, false} {
		_, decision, err := o.applySignIn(ctx, "https://id.example", profile, Decision{Role: "admin"}, mapping)
		if err != nil || !decision.Refused() || decision.Applied {
			t.Fatalf("suspended sign-in: %+v, %v", decision, err)
		}
	}
	var role string
	if err := store.DB.QueryRowContext(ctx, "SELECT role FROM users WHERE id=?", u.ID).Scan(&role); err != nil || role != "viewer" {
		t.Fatalf("suspended user role=%q, %v", role, err)
	}
}
