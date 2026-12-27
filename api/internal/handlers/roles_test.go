package handlers

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func newRolesServer(t *testing.T) (*httptest.Server, *db.Store) {
	t.Helper()
	store := newTestStore(t)
	r := chi.NewRouter()
	roleTestAdmin(t, r, store)
	MountRoles(r, store)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, store
}

func TestRoles_ListIncludesBuiltins(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, body := doReq(t, "GET", srv.URL+"/roles", nil)
	if status != 200 {
		t.Fatalf("list want 200 got %d body=%s", status, body)
	}
	var roles []roleDTO
	if err := json.Unmarshal(body, &roles); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byName := map[string]roleDTO{}
	for _, r := range roles {
		byName[r.Name] = r
	}
	for _, name := range []string{"admin", "operator", "viewer"} {
		if !byName[name].Builtin {
			t.Errorf("role %q not present/builtin", name)
		}
		assertPanelRoleActions(t, body, name, name != "admin", false)
	}
	assertPanelRoleActions(t, body, assignedServersOnly, false, false)
	// admin carries the wildcard; operator can write servers.
	if got := byName["admin"].Permissions; len(got) != 1 || got[0] != "*" {
		t.Errorf("admin perms = %v, want [*]", got)
	}
	if !containsStr(byName["operator"].Permissions, "servers:write") {
		t.Errorf("operator missing servers:write: %v", byName["operator"].Permissions)
	}
}

// TestRoles_CreateSetsJSONContentType is the F-083 regression test: POST
// /roles's 201 response must carry Content-Type: application/json. net/http
// snapshots headers at WriteHeader, so calling WriteHeader(201) before the
// JSON encoder set the header (as this handler used to) leaves the body
// sniffed as text/plain.
func TestRoles_CreateSetsJSONContentType(t *testing.T) {
	srv, _ := newRolesServer(t)
	body, err := json.Marshal(map[string]any{
		"name":        "ct-check",
		"description": "Content-Type regression",
		"permissions": []string{"servers:read"},
	})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/roles", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		got, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 201; body=%s", resp.StatusCode, got)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
}

func containsStr(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

func TestRoles_Catalog(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, body := doReq(t, "GET", srv.URL+"/roles/permissions", nil)
	if status != 200 {
		t.Fatalf("catalog want 200 got %d body=%s", status, body)
	}
	var out struct {
		GrantableKeys []string `json:"grantableKeys"`
		Groups        []struct {
			Resource    string `json:"resource"`
			Permissions []struct {
				Key        string `json:"key"`
				Namespaced bool   `json:"namespaced"`
			} `json:"permissions"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Groups) == 0 || len(out.GrantableKeys) != 126 || slices.Contains(out.GrantableKeys, "*") {
		t.Fatalf("unexpected panel role options: %+v", out)
	}
	for _, group := range out.Groups {
		for _, permission := range group.Permissions {
			if !slices.Contains(out.GrantableKeys, permission.Key) {
				t.Errorf("missing primary administrator grant %s", permission.Key)
			}
		}
	}
}

func TestRolesCatalogChecksLivePanelAuthority(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "panel-author", "roles:read", "roles:create", "servers:security", "config:auth:read",
		"roles:manage", "bindings:assign", "bindings:revoke", "scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete")
	seedRole(t, store, "whole-local", "servers:read", "servers:security", "cluster:usage:read")
	holder := seedUser(t, store, "panel-author", "panel-author", "")
	pgBind(t, store, holder, "panel-author")
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid)
		VALUES(?, 'whole-local', 'local','*','workload','local-generation')`, holder); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO workload_permission_targets(role_name, permission, target_uid) VALUES
		('panel-author','servers:security','runAsUser'),('whole-local','servers:security','fsGroup')`); err != nil {
		t.Fatal(err)
	}
	h, sessions := bindingTestRouter(t, store, holder, reg)
	u := loadedBindingUser(t, sessions, holder)
	if !u.Can("servers:read", true, "local", "*") {
		t.Fatal("fixture missing independent workload authority")
	}
	keys := func() []string {
		t.Helper()
		w := rawBindingRequest(t, h, "GET", "/roles/permissions", nil)
		var res struct {
			GrantableKeys []string `json:"grantableKeys"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || res.GrantableKeys == nil {
			t.Fatalf("catalog: %d %s", w.Code, w.Body)
		}
		return res.GrantableKeys
	}
	got := keys()
	slices.Sort(got)
	if !slices.Equal(got, []string{"config:auth:read", "roles:create", "roles:read", "servers:security"}) {
		t.Fatalf("incorrect grant ceiling %v", got)
	}
	w := rawBindingRequest(t, h, "GET", "/roles/permissions/options?key=servers:security", nil)
	var options map[string][]fleetTargetOption
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &options) != nil || len(options["servers:security"]) != 1 || options["servers:security"][0].ID != "runAsUser" {
		t.Fatalf("panel options included supplemental selectors: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		permission string
		want       int
	}{
		{"servers:read", 403}, {"roles:manage", 403}, {"bindings:assign", 403}, {"config:auth:read", 201},
	} {
		w := rawBindingRequest(t, h, "POST", "/roles", map[string]any{"name": "created", "permissions": []string{tc.permission}})
		if w.Code != tc.want {
			t.Fatalf("%s: %d %s", tc.permission, w.Code, w.Body)
		}
	}
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='panel-author' AND permission IN ('roles:manage','roles:create')"); err != nil {
		t.Fatal(err)
	}
	if got := keys(); len(got) != 0 {
		t.Fatalf("read-only role offered grants: %v", got)
	}
}

func TestRoles_CreateAndDelete(t *testing.T) {
	srv, store := newRolesServer(t)
	status, body := doReq(t, "POST", srv.URL+"/roles", map[string]any{
		"name":        "support",
		"description": "Help desk",
		"permissions": []string{"servers:read", "servers:console", "backups:read"},
	})
	if status != 201 {
		t.Fatalf("create want 201 got %d body=%s", status, body)
	}
	var got roleDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Builtin || len(got.Permissions) != 3 {
		t.Fatalf("unexpected role: %+v", got)
	}

	// Delete the unused custom role.
	status, body = doReq(t, "DELETE", srv.URL+"/roles/support", nil)
	if status != 204 {
		t.Fatalf("delete want 204 got %d body=%s", status, body)
	}
	var n int
	_ = store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM role_permissions WHERE role_name='support'`).Scan(&n)
	if n != 0 {
		t.Fatalf("permission rows not cleaned up: %d", n)
	}
}

func TestRoles_CreateRejectsWildcardAndUnknown(t *testing.T) {
	srv, _ := newRolesServer(t)
	for _, perm := range []string{"*", "servers:teleport"} {
		status, _ := doReq(t, "POST", srv.URL+"/roles", map[string]any{
			"name":        "bad",
			"permissions": []string{perm},
		})
		if status != 400 {
			t.Errorf("perm %q: want 400 got %d", perm, status)
		}
	}
}

func TestRoles_CreateRejectsDuplicate(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, _ := doReq(t, "POST", srv.URL+"/roles", map[string]any{
		"name": "viewer", "permissions": []string{"servers:read"},
	})
	if status != 409 {
		t.Fatalf("duplicate name want 409 got %d", status)
	}
}

func TestRoles_AdminImmutable(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, _ := doReq(t, "PATCH", srv.URL+"/roles/admin", map[string]any{
		"permissions": []string{"servers:read"},
	})
	if status != 400 {
		t.Fatalf("editing admin want 400 got %d", status)
	}
	status, _ = doReq(t, "DELETE", srv.URL+"/roles/admin", nil)
	if status != 400 {
		t.Fatalf("deleting admin want 400 got %d", status)
	}
}

func TestRoles_OperatorEditable(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, body := doReq(t, "PATCH", srv.URL+"/roles/operator", map[string]any{
		"permissions": []string{"servers:read", "servers:write"},
	})
	if status != 200 {
		t.Fatalf("editing operator want 200 got %d body=%s", status, body)
	}
	var got roleDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Permissions) != 2 {
		t.Fatalf("operator perms not replaced: %v", got.Permissions)
	}
}

func TestRoles_UpdateDescriptionOnly(t *testing.T) {
	srv, store := newRolesServer(t)
	if _, err := store.DB.ExecContext(t.Context(),
		`INSERT INTO roles(name, builtin, description) VALUES ('support', 0, 'old')`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	if _, err := store.DB.ExecContext(t.Context(),
		`INSERT INTO role_permissions(role_name, permission) VALUES ('support', 'servers:read')`); err != nil {
		t.Fatalf("seed perm: %v", err)
	}
	status, body := doReq(t, "PATCH", srv.URL+"/roles/support", map[string]any{
		"description": "new desc",
	})
	if status != 200 {
		t.Fatalf("update want 200 got %d body=%s", status, body)
	}
	var got roleDTO
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Description != "new desc" {
		t.Errorf("description = %q, want 'new desc'", got.Description)
	}
	// Permissions are untouched when only the description changes.
	if len(got.Permissions) != 1 || got.Permissions[0] != "servers:read" {
		t.Errorf("permissions changed unexpectedly: %v", got.Permissions)
	}
}

func TestRoles_UpdateNotFound(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, _ := doReq(t, "PATCH", srv.URL+"/roles/ghost", map[string]any{
		"description": "x",
	})
	if status != 404 {
		t.Fatalf("update missing role want 404 got %d", status)
	}
}

func TestRoles_DeleteNotFound(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, _ := doReq(t, "DELETE", srv.URL+"/roles/ghost", nil)
	if status != 404 {
		t.Fatalf("delete missing role want 404 got %d", status)
	}
}

func TestRoles_DeleteBuiltinRejected(t *testing.T) {
	srv, _ := newRolesServer(t)
	status, _ := doReq(t, "DELETE", srv.URL+"/roles/viewer", nil)
	if status != 400 {
		t.Fatalf("deleting builtin want 400 got %d", status)
	}
}

func TestRoles_DeleteInUseRejected(t *testing.T) {
	srv, store := newRolesServer(t)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO roles(name, builtin) VALUES ('support', 0)`); err != nil {
		t.Fatalf("seed role: %v", err)
	}
	uid := seedUser(t, store, "kim", "viewer", "longenoughpw1")
	if _, err := store.DB.ExecContext(t.Context(),
		`INSERT INTO user_role_bindings(user_id,role_name,namespace,binding_kind,registration_uid,namespace_uid) VALUES (?, 'support','team-a','workload','local-generation','team-a-generation')`, uid); err != nil {
		t.Fatalf("seed binding: %v", err)
	}
	status, list := doReq(t, "GET", srv.URL+"/roles", nil)
	if status != http.StatusOK {
		t.Fatalf("GET roles: %d %s", status, list)
	}
	assertPanelRoleActions(t, list, "support", false, false)
	status, _ = doReq(t, "DELETE", srv.URL+"/roles/support", nil)
	if status != 409 {
		t.Fatalf("delete in-use want 409 got %d", status)
	}
}
