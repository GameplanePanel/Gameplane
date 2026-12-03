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
	status, data := doReq(t, "GET", srv.URL+"/users/lookup?username=candidate2", nil)
	var selected map[string]any
	if status != 200 || json.Unmarshal(data, &selected) != nil || len(selected) != 2 || selected["username"] != "candidate2" {
		t.Fatalf("exact lookup: %d %s", status, data)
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
	status, data = doReq(t, "POST", srv.URL+"/users", map[string]any{"username": "local", "role": "@assigned-servers-only", "password": "local-account-password"})
	if status != 200 {
		t.Fatalf("credentialed create: %d %s", status, data)
	}
}
