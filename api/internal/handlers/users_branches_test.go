package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// These tests sweep the validation / error branches of the user handlers
// that the happy-path tests in users_test.go don't reach. A JSON array
// body ([]int) decodes-fails against the handler's request struct, which
// is the cleanest way to hit the "bad request" branch through doReq.

func TestUsers_Create_ValidationBranches(t *testing.T) {
	srv, _, _ := newAdminUsersServer(t)
	cases := []struct {
		name string
		body any
		want int
	}{
		{"bad json", []int{1}, http.StatusBadRequest},
		{"invalid username", map[string]any{"username": "bad name!", "role": "viewer", "password": "longenoughpw1"}, http.StatusBadRequest},
		{"invalid email", map[string]any{"username": "okuser", "role": "viewer", "email": "not-an-email", "password": "longenoughpw1"}, http.StatusBadRequest},
		{"display name in email", map[string]any{"username": "okuser", "role": "viewer", "email": "Player <player@example.com>"}, http.StatusBadRequest},
		{"no default role for pending user", map[string]any{"username": "pendinguser"}, http.StatusBadRequest},
		{"invalid role", map[string]any{"username": "okuser2", "role": "superhero", "password": "longenoughpw1"}, http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doReq(t, "POST", srv.URL+"/users", tc.body)
			if status != tc.want {
				t.Fatalf("status=%d want %d body=%s", status, tc.want, body)
			}
		})
	}
}

func TestUsers_Create_ExplicitViewerInvitationIsPending(t *testing.T) {
	srv, _, _ := newAdminUsersServer(t)
	status, body := doReq(t, "POST", srv.URL+"/users", map[string]any{"username": "pendinguser", "role": "viewer"})
	if status != http.StatusOK {
		t.Fatalf("status=%d body=%s", status, body)
	}
	var u userDTO
	if err := json.Unmarshal(body, &u); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if u.Provider != "pending" {
		t.Fatalf("provider=%q want pending", u.Provider)
	}
	if u.Role != "viewer" {
		t.Fatalf("role=%q want selected viewer", u.Role)
	}
}

func TestUsersMeAccessResetNoticeIsPersonal(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	self := seedUser(t, store, "notice-self", assignedServersOnly, "notice-password")
	other := seedUser(t, store, "notice-other", "viewer", "other-password")
	sessions := auth.NewSessionStore(store)
	token, _, err := sessions.Create(ctx, self)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Use(sessions.Authenticate)
	MountUsers(router, store, sessions, testClusterLister{})
	check := func(want bool) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/users/me", nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		var body map[string]any
		if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || rr.Code != http.StatusOK {
			t.Fatalf("status %d, err=%v", rr.Code, err)
		}
		value, exists := body["accessResetNotice"]
		if exists != want || want && value != true || strings.Contains(rr.Body.String(), "secret-review") {
			t.Fatalf("notice want %t without private metadata, got %s", want, rr.Body)
		}
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const add = `INSERT INTO access_reset_review(id,subject_id,source,cluster,namespace,server_name) VALUES (?,?,?,'secret-review-cluster','secret-review-space','secret-review-server')`
	check(false)
	exec(add, "secret-review-other", other, "collaborator")
	exec(add, "secret-review-inventory", self, "inventory")
	exec(add, "secret-review-returned", self, "returning-observation")
	check(false)
	for _, source := range []string{"collaborator", "supplemental"} {
		exec(add, "secret-review-self", self, source)
		check(true)
		exec("UPDATE access_reset_review SET disposition='keep-removed' WHERE id='secret-review-self'")
		check(true)
		exec("DELETE FROM access_reset_review WHERE id='secret-review-self'")
		check(false)
	}
}

func TestUsers_Me(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		srv, _, _ := newUsersServer(t, nil) // no caller middleware
		status, _ := doReq(t, "GET", srv.URL+"/users/me", nil)
		if status != http.StatusUnauthorized {
			t.Fatalf("status=%d want 401", status)
		}
	})
	t.Run("returns the caller with its permission set", func(t *testing.T) {
		caller := &auth.User{
			ID: 7, Username: "self", Role: "operator",
			Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": {"servers:read": {}, "servers:write": {}}}},
		}
		srv, _, _ := newUsersServer(t, caller)
		status, body := doReq(t, "GET", srv.URL+"/users/me", nil)
		if status != http.StatusOK {
			t.Fatalf("status=%d body=%s", status, body)
		}
		var u userDTO
		if err := json.Unmarshal(body, &u); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if u.Username != "self" || len(u.Permissions["*"]) != 2 {
			t.Fatalf("unexpected me payload: %+v", u)
		}
	})
	t.Run("includes permissionsByCluster for multi-cluster access checking", func(t *testing.T) {
		// User with permissions on different clusters to verify permissionsByCluster
		// structure is preserved separately from the flattened permissions field.
		caller := &auth.User{
			ID: 42, Username: "multicluster", Role: "operator",
			Perms: map[string]map[string]map[string]struct{}{
				"local": {
					"*":      {"servers:read": {}, "servers:write": {}},
					"team-a": {"captures:manage": {}},
				},
				"prod": {
					"*": {"servers:read": {}},
				},
			},
		}
		srv, _, _ := newUsersServer(t, caller)
		status, body := doReq(t, "GET", srv.URL+"/users/me", nil)
		if status != http.StatusOK {
			t.Fatalf("status=%d body=%s", status, body)
		}
		var u userDTO
		if err := json.Unmarshal(body, &u); err != nil {
			t.Fatalf("decode: %v", err)
		}

		// Verify permissionsByCluster structure preserves cluster dimension.
		if u.PermissionsByCluster == nil {
			t.Fatal("permissionsByCluster should not be nil")
		}

		// local cluster should have both namespace "*" and "team-a".
		if _, ok := u.PermissionsByCluster["local"]; !ok {
			t.Fatalf("local cluster not found in permissionsByCluster: %+v", u.PermissionsByCluster)
		}
		if _, ok := u.PermissionsByCluster["local"]["*"]; !ok {
			t.Fatalf("local/* namespace not found: %+v", u.PermissionsByCluster["local"])
		}
		if _, ok := u.PermissionsByCluster["local"]["team-a"]; !ok {
			t.Fatalf("local/team-a namespace not found: %+v", u.PermissionsByCluster["local"])
		}

		// prod cluster should only have "*", not "team-a".
		if _, ok := u.PermissionsByCluster["prod"]; !ok {
			t.Fatalf("prod cluster not found in permissionsByCluster: %+v", u.PermissionsByCluster)
		}
		if _, ok := u.PermissionsByCluster["prod"]["team-a"]; ok {
			t.Fatalf("prod should not have team-a binding: %+v", u.PermissionsByCluster["prod"])
		}

		// Verify capture:manage only appears under local/team-a, not under prod.
		if slices.Contains(u.PermissionsByCluster["prod"]["*"], "captures:manage") {
			t.Fatalf("captures:manage should not appear in prod cluster: %v", u.PermissionsByCluster["prod"]["*"])
		}
		if !slices.Contains(u.PermissionsByCluster["local"]["team-a"], "captures:manage") {
			t.Fatalf("captures:manage should appear in local/team-a: %v", u.PermissionsByCluster["local"]["team-a"])
		}

		// Verify the legacy flattened "permissions" field is still present in the response.
		if len(u.Permissions) == 0 {
			t.Fatal("legacy permissions field should be present in response")
		}
	})
}

func TestUsers_Delete_SuccessCleansBindings(t *testing.T) {
	srv, store, _ := newAdminUsersServer(t)
	// Two managers so deleting one doesn't trip the last-manager guard.
	_ = seedUser(t, store, "keepadmin", "admin", "longenoughpw1")
	victim := seedUser(t, store, "goner", "admin", "longenoughpw1")
	if _, err := store.DB.ExecContext(t.Context(),
		`INSERT INTO user_role_bindings(user_id, role_name, namespace) VALUES (?, 'viewer', 'team-a')`, victim); err != nil {
		t.Fatalf("seed binding: %v", err)
	}

	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace,evidence)
		VALUES ('former','supplemental',?,'local','*','{"priorRole":"viewer"}')`, victim); err != nil {
		t.Fatal(err)
	}
	status, body := doReq(t, "DELETE", srv.URL+"/users/"+strconv.FormatInt(victim, 10), nil)
	if status != http.StatusNoContent {
		t.Fatalf("status=%d body=%s want 204", status, body)
	}
	var n int
	if err := store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM user_role_bindings WHERE user_id=?`, victim).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("bindings not cleaned up: %d", n)
	}
	if err := store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM access_reset_review r JOIN users u ON u.id=r.decided_by
		WHERE r.subject_id=? AND r.id='former' AND r.disposition='account-deleted' AND r.decided_at<>'' AND u.username='admin-fixture'
		AND r.evidence='{"priorRole":"viewer"}'`, victim).Scan(&n); err != nil || n != 1 {
		t.Fatalf("missing deletion receipt: %d %v", n, err)
	}
	if rows, err := reviewItems(t.Context(), store.DB, victim); err != nil || len(rows) != 0 {
		t.Fatalf("deleted person still pending: %v %v", rows, err)
	}
}

func TestUsers_Delete_BadID(t *testing.T) {
	srv, _, _ := newUsersServer(t, &auth.User{ID: 1, Role: "admin"})
	status, _ := doReq(t, "DELETE", srv.URL+"/users/not-a-number", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("status=%d want 400", status)
	}
}

func TestUsers_Update_Branches(t *testing.T) {
	srv, store, _ := newAdminUsersServer(t)
	id := seedUser(t, store, "ulla", "viewer", "longenoughpw1")
	sid := strconv.FormatInt(id, 10)

	t.Run("bad id", func(t *testing.T) {
		status, _ := doReq(t, "PATCH", srv.URL+"/users/xyz", map[string]any{"displayName": "x"})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("bad json", func(t *testing.T) {
		status, _ := doReq(t, "PATCH", srv.URL+"/users/"+sid, []int{1})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("invalid email", func(t *testing.T) {
		status, _ := doReq(t, "PATCH", srv.URL+"/users/"+sid, map[string]any{"email": "nope"})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("displayName update on a missing user is 404 (fetchByID path)", func(t *testing.T) {
		status, _ := doReq(t, "PATCH", srv.URL+"/users/424242", map[string]any{"displayName": "ghost"})
		if status != http.StatusNotFound {
			t.Fatalf("status=%d want 404", status)
		}
	})
	t.Run("role update on a missing user is 404 (RowsAffected path)", func(t *testing.T) {
		status, _ := doReq(t, "PATCH", srv.URL+"/users/535353", map[string]any{"role": "operator"})
		if status != http.StatusNotFound {
			t.Fatalf("status=%d want 404", status)
		}
	})
}

// Demoting the only user who can manage users is refused even when the
// caller is someone else (the system-wide last-manager guard).
func TestUsers_Update_DemoteLastManagerRejected(t *testing.T) {
	srv, store, _ := newAdminUsersServer(t)
	id := seedUser(t, store, "soleadmin", "admin", "longenoughpw1")
	pgBind(t, store, id, "admin")
	status, body := doReq(t, "PATCH", srv.URL+"/users/"+strconv.FormatInt(id, 10), map[string]any{"role": "viewer"})
	if status != http.StatusConflict {
		t.Fatalf("status=%d body=%s want 409", status, body)
	}
}

func TestUsers_ResetPassword_Branches(t *testing.T) {
	srv, store, _ := newAdminUsersServer(t)
	id := seedUser(t, store, "rosa", "viewer", "")
	sid := strconv.FormatInt(id, 10)

	t.Run("bad id", func(t *testing.T) {
		status, _ := doReq(t, "POST", srv.URL+"/users/zzz/reset-password", map[string]any{"password": "longenoughpw1"})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("bad json", func(t *testing.T) {
		status, _ := doReq(t, "POST", srv.URL+"/users/"+sid+"/reset-password", []int{1})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("missing user is 404", func(t *testing.T) {
		status, _ := doReq(t, "POST", srv.URL+"/users/787878/reset-password", map[string]any{"password": "longenoughpw1"})
		if status != http.StatusNotFound {
			t.Fatalf("status=%d want 404", status)
		}
	})
}

func TestUsers_Bindings_Branches(t *testing.T) {
	saved := scope.AllowedNamespaces
	t.Cleanup(func() { scope.AllowedNamespaces = saved })
	scope.AllowedNamespaces = []string{scope.DefaultNamespace, "team-a"}

	srv, store, _ := newBindingTestServer(t)
	id := seedUser(t, store, "bindme", "viewer", "longenoughpw1")
	if err := store.SetClusterRoleBinding(t.Context(), nil, id, scope.DefaultCluster, "viewer"); err != nil {
		t.Fatal(err)
	}
	sid := strconv.FormatInt(id, 10)

	t.Run("list bad id", func(t *testing.T) {
		status, _ := doBindingReq(t, "GET", srv.URL+"/users/nan/bindings", nil)
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("add bad id", func(t *testing.T) {
		status, _ := doBindingReq(t, "POST", srv.URL+"/users/nan/bindings", map[string]any{"roleName": "operator", "namespace": "team-a"})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("add bad json", func(t *testing.T) {
		status, _ := doBindingReq(t, "POST", srv.URL+"/users/"+sid+"/bindings", []int{1})
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("add to a missing user is 404", func(t *testing.T) {
		status, _ := doBindingReq(t, "POST", srv.URL+"/users/9988/bindings", map[string]any{"roleName": "operator", "namespace": "team-a"})
		if status != http.StatusNotFound {
			t.Fatalf("status=%d want 404", status)
		}
	})
	t.Run("delete bad id", func(t *testing.T) {
		status, _ := doBindingReq(t, "DELETE", srv.URL+"/users/nan/bindings/operator/team-a", nil)
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
	t.Run("delete logical primary binding is rejected", func(t *testing.T) {
		status, _ := doBindingReq(t, "DELETE", srv.URL+"/users/"+sid+"/bindings/viewer/*", nil)
		if status != http.StatusBadRequest {
			t.Fatalf("status=%d want 400", status)
		}
	})
}

// Last user manager survives concurrent demotion requests that both try to
// remove user-management access; without serialization, both requests would
// pass the guard before either writes.
func TestUsers_LastUserManagerSurvivesConcurrentDemotions(t *testing.T) {
	store := newTestStore(t)
	a := seedUser(t, store, "um-user-a", "admin", "account-a-password")
	b := seedUser(t, store, "um-user-b", "admin", "account-b-password")
	pgBind(t, store, a, "admin")
	pgBind(t, store, b, "admin")
	router := chi.NewRouter()
	MountUsers(router, store, auth.NewSessionStore(store), testClusterLister{})
	demote := func(actor, target int64) int {
		ctx := auth.WithUser(t.Context(), &auth.User{ID: actor, Role: "admin"})
		req := httptest.NewRequestWithContext(ctx, "PATCH", "/users/"+strconv.FormatInt(target, 10), strings.NewReader(`{"role":"viewer"}`))
		rr := httptest.NewRecorder()
		router.ServeHTTP(rr, req)
		return rr.Code
	}
	var wg sync.WaitGroup
	var statusA, statusB int
	wg.Add(2)
	go func() { defer wg.Done(); statusA = demote(a, b) }()
	go func() { defer wg.Done(); statusB = demote(b, a) }()
	wg.Wait()
	if (statusA != http.StatusOK || statusB != http.StatusForbidden) && (statusB != http.StatusOK || statusA != http.StatusForbidden) {
		t.Fatalf("concurrent demotions returned %d and %d", statusA, statusB)
	}
	count, err := store.UserManagerCount(t.Context())
	if count != 1 || err != nil {
		t.Fatalf("remaining managers=%d, err=%v", count, err)
	}
}
