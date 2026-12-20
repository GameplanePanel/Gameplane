package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestNullableAccountProfiles(t *testing.T) {
	nullableAccountProfiles(t, newTestStore(t))
}

func nullableAccountProfiles(t *testing.T, store *db.Store) {
	t.Helper()
	seedRole(t, store, "account-reader", "users:read")
	actor := workloadTestActor(t, store, "reader", "account-reader")
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO users(username,display_name,email) VALUES
		('name-only','Visible',NULL),('email-only',NULL,'player@example.org')`); err != nil {
		t.Fatal(err)
	}
	h := userHandler{db: store}
	rr := httptest.NewRecorder()
	h.list(rr, httptest.NewRequestWithContext(auth.WithUser(t.Context(), actor), http.MethodGet, "/users", nil))
	var rows []userDTO
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &rows) != nil || len(rows) != 3 {
		t.Fatalf("account directory HTTP %d: %s", rr.Code, rr.Body)
	}
	for i, want := range []struct{ username, name, email string }{
		{"reader", "", ""}, {"name-only", "Visible", ""}, {"email-only", "", "player@example.org"},
	} {
		u := rows[i]
		if u.Username != want.username || u.DisplayName != want.name || u.Email != want.email || u.Provider != "pending" {
			t.Fatalf("unexpected directory row %d: %+v", i, u)
		}
		got, err := h.fetchByID(t.Context(), u.ID)
		if err != nil || got.Username != u.Username || got.DisplayName != u.DisplayName || got.Email != u.Email || got.Provider != u.Provider {
			t.Fatalf("individual account disagrees with directory row %d: %+v err=%v", i, got, err)
		}
	}
}

func TestGranularDirectoryAndVisibleAccountChanges(t *testing.T) {
	caller := &auth.User{}
	srv, store, _ := newUsersServer(t, caller)
	seedRole(t, store, "directory-peer", "users:list")
	caller.ID = seedUser(t, store, "directory-operator", "directory-peer", "")
	bindAccountActor(t, store, caller, "directory-peer")
	target := seedUser(t, store, "directory-player", assignedServersOnly, "")
	protected := seedUser(t, store, "directory-admin", "admin", "long-password-123")
	pgBind(t, store, protected, "admin")
	path := func(id int64) string { return srv.URL + "/users/" + strconv.FormatInt(id, 10) }
	code, body := doReq(t, http.MethodGet, srv.URL+"/users", nil)
	var entries []map[string]any
	if code != 200 || json.Unmarshal(body, &entries) != nil || len(entries) != 3 {
		t.Fatalf("directory = %d %s", code, body)
	}
	for _, v := range entries {
		if len(v) != 2 || v["id"] == nil || v["username"] == nil {
			t.Fatalf("directory disclosed other fields: %v", v)
		}
	}
	code, body = doReq(t, http.MethodGet, srv.URL+"/users?usernamePrefix=DIRECTORY-P", nil)
	if code != 200 || json.Unmarshal(body, &entries) != nil || len(entries) != 1 || entries[0]["username"] != "directory-player" || len(entries[0]) != 2 {
		t.Fatalf("username suggestions returned %d %s", code, body)
	}
	code, body = doReq(t, http.MethodGet, srv.URL+"/users?usernamePrefix=directory_", nil)
	if code != 200 || json.Unmarshal(body, &entries) != nil || len(entries) != 0 {
		t.Fatalf("underscore matched as a wildcard: %d %s", code, body)
	}
	if code, _ = doReq(t, http.MethodGet, path(target)+"/profile", nil); code != 403 {
		t.Fatalf("list-only profile = %d", code)
	}
	grant := func(key string) {
		t.Helper()
		if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO role_permissions(role_name,permission) VALUES ('directory-peer',?)", key); err != nil {
			t.Fatal(err)
		}
	}
	grant("users:edit")
	if code, _ = doReq(t, http.MethodPatch, path(target), map[string]string{"displayName": "New"}); code != 403 {
		t.Fatalf("edit without view = %d", code)
	}
	grant("users:profile:read")
	if code, _ = doReq(t, http.MethodDelete, path(target), nil); code != 403 {
		t.Fatalf("edit-only deletion = %d", code)
	}
	code, body = doReq(t, http.MethodPatch, path(target), map[string]string{"displayName": "New", "email": "ordinary@example.org"})
	var edited map[string]any
	if code != 200 || json.Unmarshal(body, &edited) != nil || edited["displayName"] != "New" || edited["email"] != "ordinary@example.org" || len(edited) != 4 {
		t.Fatalf("profile update returned %d %s", code, body)
	}
	if code, _ = doReq(t, http.MethodPatch, path(target), map[string]string{"role": "admin", "displayName": "New"}); code != 403 {
		t.Fatalf("mixed role/profile edit = %d", code)
	}
	grant("users:delete")
	for _, method := range []string{http.MethodPatch, http.MethodDelete} {
		if code, _ = doReq(t, method, path(protected), map[string]string{"displayName": "Should not change"}); code != 403 {
			t.Fatalf("protected %s = %d", method, code)
		}
	}
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='directory-peer' AND permission='users:profile:read'"); err != nil {
		t.Fatal(err)
	}
	if code, _ = doReq(t, http.MethodDelete, path(target), nil); code != 403 {
		t.Fatalf("stale delete without target view = %d", code)
	}
	grant("users:profile:read")
	if code, _ = doReq(t, http.MethodDelete, path(target), nil); code != 204 {
		t.Fatalf("visible target delete = %d", code)
	}
}
