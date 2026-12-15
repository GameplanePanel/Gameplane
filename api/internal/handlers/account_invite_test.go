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
	status, data := doReq(t, "GET", srv.URL+"/users/lookup?username=candidate2", nil)
	var selected map[string]any
	if status != 200 || json.Unmarshal(data, &selected) != nil || len(selected) != 2 || selected["username"] != "candidate2" {
		t.Fatalf("exact lookup: %d %s", status, data)
	}
	if status, _ := doReq(t, "GET", srv.URL+"/users?usernamePrefix=candidate", nil); status != 403 {
		t.Fatalf("exact lookup allowed username prefix search: %d", status)
	}
	var count int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM users WHERE username LIKE 'candidate%'").Scan(&count); err != nil || count != 1 {
		t.Fatalf("persisted accounts=%d err=%v", count, err)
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
