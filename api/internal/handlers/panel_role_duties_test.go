package handlers

import (
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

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
	h, _ := bindingTestRouter(t, store, actor, bindingTestRegistry())
	patch := func(text string, want int) {
		t.Helper()
		r := rawBindingRequest(t, h, http.MethodPatch, "/roles/team-observer", map[string]string{"description": text})
		if r.Code != want {
			t.Fatalf("edit: %d want %d: %s", r.Code, want, r.Body)
		}
	}
	patch("ordinary recipient", 200)
	pgBind(t, store, subject, "admin")
	patch("protected recipient", 403)
	var saved string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT description FROM roles WHERE name='team-observer'").Scan(&saved); err != nil || saved != "ordinary recipient" {
		t.Fatalf("protected edit was not atomic: %q %v", saved, err)
	}
}
