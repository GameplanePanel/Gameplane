package handlers

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A delegated manager may create accounts with an ordinary role but not with
// a role that carries a privileged permission; a full admin may do both.
func TestUsersPriv_CreateRoleGrantGate(t *testing.T) {
	caller := &auth.User{}
	srv, store, _ := newUsersServer(t, caller)
	seedRole(t, store, "account-manager", "users:manage", "users:lookup", "roles:read", "servers:read")
	caller.ID = seedUser(t, store, "delegated-manager", "account-manager", "")
	bindAccountActor(t, store, caller, "account-manager")
	seedRole(t, store, "up-create-priv", "users:manage")
	seedRole(t, store, "up-create-plain", "servers:read")

	status, body := doReq(t, "POST", srv.URL+"/users", map[string]any{
		"username": "up-new-priv", "password": "longenoughpw1", "role": "up-create-priv",
	})
	if status != http.StatusForbidden {
		t.Fatalf("delegated manager creating privileged-role user: want 403 got %d body=%s", status, body)
	}

	status, body = doReq(t, "POST", srv.URL+"/users", map[string]any{
		"username": "up-new-plain", "password": "longenoughpw1", "role": "up-create-plain",
	})
	if status != http.StatusOK {
		t.Fatalf("delegated manager creating plain-role user: want 200 got %d body=%s", status, body)
	}

	bindAccountActor(t, store, caller, rbac.RoleAdmin)
	status, body = doReq(t, "POST", srv.URL+"/users", map[string]any{
		"username": "up-new-admin", "password": "longenoughpw1", "role": "up-create-priv",
	})
	if status != http.StatusOK {
		t.Fatalf("full admin creating privileged-role user: want 200 got %d body=%s", status, body)
	}
}

// Changing a privileged account is refused for a delegated manager, and
// granting a privileged role through an edit is refused too. Self-edits pass.
func TestUsersPriv_UpdateGates(t *testing.T) {
	caller := pgUser(0, "users:manage", "roles:manage")
	srv, store, _ := newUsersServer(t, caller)
	seedRole(t, store, "profile-manager", "users:manage", "roles:manage", "users:profile:read", "roles:read")
	caller.ID = seedUser(t, store, "up-upd-manager", "profile-manager", "")
	bindAccountActor(t, store, caller, "profile-manager")
	seedRole(t, store, "up-upd-priv", "users:manage")
	seedRole(t, store, "up-upd-plain", "servers:read")
	privTarget := seedUser(t, store, "up-upd-target", "viewer", "")
	pgBind(t, store, privTarget, "up-upd-priv")
	plainTarget := seedUser(t, store, "up-upd-plain-user", "viewer", "")

	patch := func(id int64, body map[string]any) (int, []byte) {
		return doReq(t, "PATCH", srv.URL+"/users/"+strconv.FormatInt(id, 10), body)
	}

	if status, body := patch(privTarget, map[string]any{"displayName": "Renamed"}); status != http.StatusForbidden {
		t.Fatalf("delegated manager editing privileged account: want 403 got %d body=%s", status, body)
	}
	if status, body := patch(plainTarget, map[string]any{"role": "up-upd-priv"}); status != http.StatusForbidden {
		t.Fatalf("delegated manager granting privileged role by edit: want 403 got %d body=%s", status, body)
	}
	if status, body := patch(caller.ID, map[string]any{"displayName": "Self"}); status != http.StatusOK {
		t.Fatalf("self edit: want 200 got %d body=%s", status, body)
	}
}

// Delete, password reset and binding changes on a privileged account are
// refused for a delegated manager.
func TestUsersPriv_DeleteResetAndBindingGates(t *testing.T) {
	caller := &auth.User{}
	srv, store, _ := newUsersServer(t, caller)
	seedRole(t, store, "binding-manager", "users:manage", "users:profile:read", "bindings:read", "scopeRoles:read", "servers:read")
	caller.ID = seedUser(t, store, "up-bind-manager", "binding-manager", "manager-fixture-password")
	bindAccountActor(t, store, caller, "binding-manager")
	seedRole(t, store, "up-bind-priv", "users:manage")
	seedRole(t, store, "up-bind-plain", "servers:read")
	target := seedUser(t, store, "up-bind-target", "viewer", "privileged-fixture-password")
	pgBind(t, store, target, "up-bind-priv")
	base := srv.URL + "/users/" + strconv.FormatInt(target, 10)

	if status, body := doReq(t, "DELETE", base, nil); status != http.StatusForbidden {
		t.Fatalf("delete privileged account: want 403 got %d body=%s", status, body)
	}
	if status, body := doReq(t, "POST", base+"/reset-password",
		map[string]any{"password": "brand-new-password-1"}); status != http.StatusForbidden {
		t.Fatalf("reset privileged password: want 403 got %d body=%s", status, body)
	}
	// A bound manager with both views can assign an ordinary workload role.
	// The identical request for a protected account must hide its existence.
	plainTarget := seedUser(t, store, "up-bind-plain-user", assignedServersOnly, "ordinary-fixture-password")
	pgBind(t, store, plainTarget, assignedServersOnly)
	ordinary := srv.URL + "/users/" + strconv.FormatInt(plainTarget, 10)
	if status, body := doReq(t, "POST", ordinary+"/reset-password", map[string]any{"password": "another-valid-password"}); status != http.StatusNoContent {
		t.Fatalf("reset ordinary account: %d %s", status, body)
	}
	routes, _ := bindingTestRouter(t, store, caller.ID, bindingTestRegistry())
	path := func(id int64) string { return "/users/" + strconv.FormatInt(id, 10) + "/bindings" }
	r := addBindingReq{RoleName: "up-bind-plain", Namespace: scope.DefaultNamespace, Cluster: scope.DefaultCluster}
	if w := remoteBindingRequest(t, routes, http.MethodPost, path(plainTarget), r); w.Code != http.StatusCreated {
		t.Fatalf("ordinary grant: %d %s", w.Code, w.Body)
	}
	if w := remoteBindingRequest(t, routes, http.MethodPost, path(target), r); w.Code != http.StatusNotFound {
		t.Fatalf("protected grant: %d %s", w.Code, w.Body)
	}
	r.RoleName = "up-bind-priv"
	if w := remoteBindingRequest(t, routes, http.MethodPost, path(plainTarget), r); w.Code != http.StatusBadRequest {
		t.Fatalf("panel privilege passed to workload: %d %s", w.Code, w.Body)
	}
	revoke := func(uid int64, want int) {
		t.Helper()
		w := remoteBindingRequest(t, routes, http.MethodDelete, path(uid)+"/up-bind-plain/"+scope.DefaultNamespace+"?cluster="+scope.DefaultCluster, nil)
		if w.Code != want {
			t.Fatalf("revoke: %d %s, want %d", w.Code, w.Body, want)
		}
	}
	revoke(target, http.StatusNotFound)
	revoke(plainTarget, http.StatusNoContent)
	if status, body := doReq(t, http.MethodDelete, ordinary, nil); status != http.StatusNoContent {
		t.Fatalf("delete ordinary account: %d %s", status, body)
	}
}

// A full administrator passes the same gates on a privileged account.
func TestUsersPriv_FullAdminChangesPrivilegedAccount(t *testing.T) {
	srv, store, _ := newAdminUsersServer(t)
	seedRole(t, store, "up-admin-priv", "users:manage")
	target := seedUser(t, store, "up-admin-target", "viewer", "initial-password")
	pgBind(t, store, target, "up-admin-priv")
	base := srv.URL + "/users/" + strconv.FormatInt(target, 10)

	if status, body := doReq(t, "PATCH", base, map[string]any{"displayName": "Admin Edit"}); status != http.StatusOK {
		t.Fatalf("full admin edit: want 200 got %d body=%s", status, body)
	}
	if status, body := doReq(t, "POST", base+"/reset-password",
		map[string]any{"password": "brand-new-password-1"}); status != http.StatusNoContent {
		t.Fatalf("full admin reset: want 204 got %d body=%s", status, body)
	}
}

// A password reset ends every session the target had, so a session token
// that worked before the reset is rejected afterwards.
func TestUsersPriv_ResetPasswordRevokesOldSession(t *testing.T) {
	srv, store, _ := newAdminUsersServer(t)
	target := seedUser(t, store, "up-reset-target", "viewer", "originalpassword")

	sessions := auth.NewSessionStore(store)
	token, _, err := sessions.Create(t.Context(), target)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	// Session cookie name as set by the auth package.
	const sessionCookieName = "gameplane_session"
	guarded := sessions.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	probe := func() int {
		rr := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/me", nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: token})
		guarded.ServeHTTP(rr, req)
		return rr.Code
	}

	if got := probe(); got != http.StatusOK {
		t.Fatalf("session before reset: want 200 got %d", got)
	}
	if status, body := doReq(t, "POST", srv.URL+"/users/"+strconv.FormatInt(target, 10)+"/reset-password",
		map[string]any{"password": "brand-new-password-1"}); status != http.StatusNoContent {
		t.Fatalf("reset: want 204 got %d body=%s", status, body)
	}
	if got := probe(); got == http.StatusOK {
		t.Fatal("old session still accepted after password reset")
	}
}

// When the transaction cannot begin, the reset is reported as a server error.
func TestUsersPriv_ResetPasswordStoreFailure(t *testing.T) {
	caller := &auth.User{ID: 1, Role: rbac.RoleAdmin}
	srv, store, _ := newUsersServer(t, caller)
	target := seedUser(t, store, "up-reset-broken", "viewer", "originalpassword")
	if err := store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	status, body := doReq(t, "POST", srv.URL+"/users/"+strconv.FormatInt(target, 10)+"/reset-password",
		map[string]any{"password": "brand-new-password-1"})
	if status != http.StatusInternalServerError {
		t.Fatalf("reset on closed store: want 500 got %d body=%s", status, body)
	}
}
