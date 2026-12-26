package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func assertPanelRoleActions(t *testing.T, body []byte, name string, edit, remove bool) {
	t.Helper()
	var roles []struct {
		Name                string
		Editable, Deletable *bool
	}
	if err := json.Unmarshal(body, &roles); err != nil {
		t.Fatalf("panel role list: %s (%v)", body, err)
	}
	for _, role := range roles {
		if role.Name == name {
			if role.Editable == nil || role.Deletable == nil || *role.Editable != edit || *role.Deletable != remove {
				t.Fatalf("expected edit=%v delete=%v for %q: %s", edit, remove, name, body)
			}
			return
		}
	}
	t.Fatalf("role %q missing: %s", name, body)
}

func TestMCPRoleReadsOmitBrowserActions(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAMEPLANE_INVITE_PUBLIC_URL", "https://panel.example.test")
	store, reg := newTestStore(t), bindingTestRegistry()
	admin := bindingTestAdmin(t, store)
	seedRole(t, store, "staff", "servers:inventory")
	subject := seedUser(t, store, "pending", assignedServersOnly, "")
	pgBind(t, store, subject, assignedServersOnly)
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET email='' WHERE id=?", subject); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,targets)
		VALUES(?,?,'','','','',0,'[]')`, subject, admin); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, sessions.MCPTokenGuard, rbac.Middleware(reg))
	MountRolesWithHelm(r, store, nil, reg)
	MountUsers(r, store, sessions, reg)
	_, bearer, err := sessions.CreateMCPToken(ctx, admin, "role-reader", 7)
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := sessions.Create(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	for _, browser := range []bool{true, false} {
		get := func(path string) []byte {
			t.Helper()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil)
			if browser {
				req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			} else {
				req.Header.Set("Authorization", "Bearer "+bearer)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s browser=%v: %d %s", path, browser, rec.Code, rec.Body)
			}
			return rec.Body.Bytes()
		}
		roles := get("/roles")
		assertPanelRoleActions(t, roles, "staff", browser, browser)
		if strings.Contains(string(roles), `"transferable":true`) != browser {
			t.Fatalf("incorrect grant controls for browser=%v: %s", browser, roles)
		}
		var catalog struct{ GrantableKeys []string }
		if err := json.Unmarshal(get("/roles/permissions"), &catalog); err != nil || catalog.GrantableKeys == nil || (len(catalog.GrantableKeys) > 0) != browser {
			t.Fatalf("catalog grant controls browser=%v: %+v %v", browser, catalog, err)
		}
		users := string(get("/users"))
		if !strings.Contains(users, `"username":"pending"`) || strings.Contains(users, `"enrollment":"manual"`) != browser ||
			strings.Contains(users, `"editable":true`) != browser {
			t.Fatalf("unexpected browser=%v account controls: %s", browser, users)
		}
	}
}

func TestGranularPanelRoleAuthoring(t *testing.T) {
	for _, tc := range []struct {
		duty                 string
		create, edit, remove int
	}{
		{"roles:create", 201, 403, 403},
		{"roles:edit", 403, 200, 403},
		{"roles:delete", 403, 403, 204},
	} {
		t.Run(tc.duty, func(t *testing.T) {
			srv, store, actor := testRoleAuthor(t, tc.duty, "users:lookup")
			seedRole(t, store, "ordinary", "users:lookup")
			seedRole(t, store, "superior", "users:read")
			status, list := doReq(t, http.MethodGet, srv.URL+"/roles", nil)
			if status != 200 {
				t.Fatalf("list: %d %s", status, list)
			}
			assertPanelRoleActions(t, list, "ordinary", tc.edit == 200, tc.remove == 204)
			assertPanelRoleActions(t, list, "superior", false, false)
			assertPanelRoleActions(t, list, "operator", false, false)
			call := func(method, path string, body any, want int) {
				t.Helper()
				code, data := doReq(t, method, srv.URL+path, body)
				if code != want {
					t.Fatalf("%s %s: %d, want %d: %s", method, path, code, want, data)
				}
			}
			call(http.MethodPost, "/roles", map[string]any{"name": "created", "permissions": []string{"users:lookup"}}, tc.create)
			call(http.MethodPatch, "/roles/ordinary", map[string]string{"description": "Reviewed"}, tc.edit)
			call(http.MethodPatch, "/roles/superior", map[string]string{"description": "Over ceiling"}, 403)
			call(http.MethodDelete, "/roles/superior", nil, 403)
			call(http.MethodDelete, "/roles/ordinary", nil, tc.remove)
			call(http.MethodPost, "/roles", map[string]any{"name": "over-ceiling", "permissions": []string{"users:read"}}, 403)
			call(http.MethodPatch, "/roles/operator", map[string]string{"description": "Built-in"}, 403)
			// Keep the stale request identity to verify the handler reloads the actor under lock.
			if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name=? AND permission='roles:read'", actor.Role); err != nil {
				t.Fatal(err)
			}
			seedRole(t, store, "after-removal", "users:lookup")
			call(http.MethodGet, "/roles", nil, 403)
			call(http.MethodPost, "/roles", map[string]any{"name": "after", "permissions": []string{"users:lookup"}}, 403)
			call(http.MethodPatch, "/roles/after-removal", map[string]string{"description": "No view"}, 403)
			call(http.MethodDelete, "/roles/after-removal", nil, 403)
		})
	}
}

func TestPanelRoleEditRechecksProtectedWorkloadAssignee(t *testing.T) {
	store := newTestStore(t)
	seedRole(t, store, "team-author", "roles:read", "roles:edit", "scopeRoles:read", "scopeRoles:edit", "bindings:read", "servers:inventory")
	actor := seedUser(t, store, "author", "team-author", "")
	pgBind(t, store, actor, "team-author")
	seedRole(t, store, "team-observer", "servers:inventory")
	subject := seedUser(t, store, "recipient", assignedServersOnly, "")
	pgBind(t, store, subject, assignedServersOnly)
	ns := scope.DefaultNamespace
	_, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES (?,'team-observer','local',?,'workload','local-generation',?)`, subject, ns, "uid-"+ns)
	if err != nil {
		t.Fatal(err)
	}
	reg := bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, actor, reg)
	canEdit := func(allowed bool) {
		t.Helper()
		r := rawBindingRequest(t, h, http.MethodGet, "/roles", nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), "recipient") || strings.Contains(r.Body.String(), "local-generation") ||
			strings.Contains(r.Body.String(), "uid-"+ns) || strings.Contains(r.Body.String(), "userId") {
			t.Fatalf("role projection returned holder or placement data: %d %s", r.Code, r.Body)
		}
		assertPanelRoleActions(t, r.Body.Bytes(), "team-observer", allowed, false)
	}
	patch := func(text string, want int) {
		t.Helper()
		r := rawBindingRequest(t, h, http.MethodPatch, "/roles/team-observer", map[string]string{"description": text})
		if r.Code != want {
			t.Fatalf("edit: %d want %d: %s", r.Code, want, r.Body)
		}
	}
	canEdit(true)
	patch("ordinary", 200)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace)
		VALUES('unresolved','supplemental',?,'local',?)`, subject, ns); err != nil {
		t.Fatal(err)
	}
	canEdit(false)
	patch("pending", 403)
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM access_reset_review WHERE id='unresolved'"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE user_role_bindings SET registration_uid='old' WHERE role_name='team-observer'"); err != nil {
		t.Fatal(err)
	}
	canEdit(false)
	patch("offline", 403)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE user_role_bindings SET registration_uid='local-generation' WHERE role_name='team-observer'"); err != nil {
		t.Fatal(err)
	}
	canEdit(true)
	pgBind(t, store, subject, "admin")
	canEdit(false)
	patch("protected recipient", 403)
	var saved string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT description FROM roles WHERE name='team-observer'").Scan(&saved); err != nil || saved != "ordinary" {
		t.Fatalf("protected edit was not atomic: %q %v", saved, err)
	}
}
