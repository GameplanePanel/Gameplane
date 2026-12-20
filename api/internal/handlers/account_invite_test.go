package handlers

import (
	"encoding/json"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestExplicitManualAccess(t *testing.T) {
	caller := &auth.User{}
	srv, store, sessions := newUsersServer(t, caller)
	seedRole(t, store, "inviter", "users:lookup", "users:invite")
	caller.ID = seedUser(t, store, "inviter", "inviter", "local-inviter-password")
	if err := store.SetClusterRoleBinding(t.Context(), nil, caller.ID, "local", "inviter"); err != nil {
		t.Fatal(err)
	}
	caller.Perms, _ = sessions.LoadPerms(t.Context(), caller.ID)
	for i, tc := range []struct {
		role, password string
		want           int
	}{
		{"", "", 400}, {"viewer", "", 403}, {"@assigned-servers-only", "", 200},
		{"@assigned-servers-only", "local-account-password", 403},
	} {
		body := map[string]any{"username": "candidate" + strconv.Itoa(i), "password": tc.password}
		if tc.role != "" {
			body["role"] = tc.role
		}
		status, data := doReq(t, "POST", srv.URL+"/users", body)
		if status != tc.want {
			t.Fatalf("create %d: got %d %s, want %d", i, status, data, tc.want)
		}
	}
	for _, field := range []string{"password", "email", "displayName"} {
		body := map[string]any{"username": "candidate-null-" + field, "role": assignedServersOnly, field: nil}
		if code, _ := doReq(t, "POST", srv.URL+"/users", body); code != 400 {
			t.Fatalf("explicit null %s created a pending account: %d", field, code)
		}
	}
	seedUser(t, store, "active", assignedServersOnly, "local-active-password")
	suspended := seedUser(t, store, "suspended", assignedServersOnly, "local-blocked-password")
	noLogin := seedUser(t, store, "no-login", assignedServersOnly, "")
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", suspended); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO oidc_links(user_id,issuer,subject,email) VALUES (?,'https://disabled.example','off','')", noLogin); err != nil {
		t.Fatal(err)
	}
	lookup := srv.URL + "/users/lookup?username="
	missing, neutral := doReq(t, "GET", lookup+"missing", nil)
	if missing != 404 {
		t.Fatalf("missing account returned %d", missing)
	}
	for _, hidden := range []string{"candidate2", "suspended", "no-login", "activ"} {
		if status, data := doReq(t, "GET", lookup+hidden, nil); status != missing || string(data) != string(neutral) {
			t.Fatalf("lookup disclosed %q: %d %s, want %d %s", hidden, status, data, missing, neutral)
		}
	}
	if status, _ := doReq(t, "GET", lookup+"active&username=suspended", nil); status != 400 {
		t.Fatalf("ambiguous account returned %d", status)
	}
	status, data := doReq(t, "GET", lookup+"active", nil)
	var selected map[string]any
	if status != 200 || json.Unmarshal(data, &selected) != nil || len(selected) != 2 || selected["username"] != "active" {
		t.Fatalf("exact lookup: %d %s", status, data)
	}
	if status, _ := doReq(t, "GET", srv.URL+"/users?usernamePrefix=candidate", nil); status != 403 {
		t.Fatalf("exact lookup allowed username prefix search: %d", status)
	}
	var count int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM users WHERE username LIKE 'candidate%'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("persisted accounts=%d err=%v", count, err)
	}
	var pending string
	if err := store.DB.QueryRowContext(t.Context(), `SELECT u.username FROM users u
		JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role
		JOIN member_account_invitations i ON i.user_id=u.id AND i.primary_role=u.role
		WHERE u.role=? AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*'
		AND i.issuer_id=? AND i.targets='[]' AND i.server_uid='' AND COALESCE(u.pw_hash,'')=''`,
		assignedServersOnly, caller.ID).Scan(&pending); err != nil || pending != "candidate2" {
		t.Fatalf("expected the one explicit account-only invitation, got %q: %v", pending, err)
	}
	for _, permission := range []string{"users:create", "users:assignRole", "roles:read"} {
		if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO role_permissions(role_name,permission) VALUES ('inviter',?)", permission); err != nil {
			t.Fatal(err)
		}
	}
	status, data = doReq(t, "POST", srv.URL+"/users", map[string]any{"username": "powerful", "role": "operator", "password": "local-account-password"})
	if status != 403 {
		t.Fatalf("grant beyond primary ceiling: %d %s", status, data)
	}
	seedRole(t, store, "approved-lookup", "users:lookup")
	status, data = doReq(t, "POST", srv.URL+"/users", map[string]any{"username": "approved", "role": "approved-lookup", "password": "local-account-password"})
	if status != 200 {
		t.Fatalf("assign approved role: %d %s", status, data)
	}
	var granted string
	if err := store.DB.QueryRowContext(t.Context(), `SELECT b.role_name FROM user_role_bindings b JOIN users u ON u.id=b.user_id WHERE u.username='approved' AND b.binding_kind='primary' AND b.role_name=u.role`).Scan(&granted); err != nil || granted != "approved-lookup" {
		t.Fatalf("assigned primary: %q %v", granted, err)
	}
	status, data = doReq(t, "POST", srv.URL+"/users", map[string]any{"username": "local", "role": "@assigned-servers-only", "password": "local-account-password"})
	if status != 200 {
		t.Fatalf("credentialed create: %d %s", status, data)
	}
}
