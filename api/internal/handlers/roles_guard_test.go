package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// newRolesServerAs mounts the role routes behind a stub that authenticates
// every request as caller.
func newRolesServerAs(t *testing.T, caller *auth.User) (*httptest.Server, *db.Store) {
	t.Helper()
	store := newTestStore(t)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), caller)))
		})
	})
	MountRoles(r, store)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, store
}

func roleTestAdmin(t *testing.T, r chi.Router, store *db.Store) {
	t.Helper()
	caller := &auth.User{ID: bindingTestAdmin(t, store)}
	bindAccountActor(t, store, caller, "admin")
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), caller)))
		})
	})
}

func testRoleAuthor(t *testing.T, keys ...string) (*httptest.Server, *db.Store, *auth.User) {
	t.Helper()
	caller := &auth.User{}
	srv, store := newRolesServerAs(t, caller)
	seedRole(t, store, "panel-author", append([]string{"roles:read"}, keys...)...)
	caller.ID = seedUser(t, store, "panel-role-writer", "panel-author", "")
	bindAccountActor(t, store, caller, "panel-author")
	return srv, store, caller
}

// seedRole inserts a custom role holding perms.
func seedRole(t *testing.T, store *db.Store, name string, perms ...string) {
	t.Helper()
	seedRoleContext(t.Context(), t, store, name, perms...)
}

func seedRoleContext(ctx context.Context, t *testing.T, store *db.Store, name string, perms ...string) {
	t.Helper()
	if _, err := store.DB.ExecContext(ctx,
		`INSERT INTO roles(name, builtin, description) VALUES (?, 0, '')`, name); err != nil {
		t.Fatalf("seed role %s: %v", name, err)
	}
	for _, p := range perms {
		if _, err := store.DB.ExecContext(ctx,
			`INSERT INTO role_permissions(role_name, permission) VALUES (?, ?)`, name, p); err != nil {
			t.Fatalf("seed permission %s on %s: %v", p, name, err)
		}
	}
}

func roleHasPermission(t *testing.T, store *db.Store, role, perm string) bool {
	t.Helper()
	var n int
	if err := store.DB.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM role_permissions WHERE role_name = ? AND permission = ?`, role, perm).Scan(&n); err != nil {
		t.Fatalf("query permission %s on %s: %v", perm, role, err)
	}
	return n > 0
}

// A role edit may not remove users:manage from the caller's own primary role.
func TestRoles_UpdateKeepsCallersOwnUserManagement(t *testing.T) {
	caller := &auth.User{Username: "um-self-user", Role: "um-self"}
	srv, store := newRolesServerAs(t, caller)
	seedRole(t, store, "um-self", "users:manage", "roles:manage", "roles:read", "servers:read")
	caller.ID = seedUser(t, store, "um-self-user", "um-self", "")
	bindAccountActor(t, store, caller, "um-self")
	// Another user can still manage users, so only the self-edit rule applies.
	seedUser(t, store, "um-self-keeper", "admin", "")

	// The old user-manager safety check is independent of the protected primary-role ceiling.
	guard := func(keys []string) string {
		t.Helper()
		msg, err := userManagementGuard(pgGuardRequest(t, caller), db.Roles{Reader: store.DB}, "um-self", keys)
		if err != nil {
			t.Fatal(err)
		}
		return msg
	}
	if guard([]string{"servers:read"}) == "" || guard([]string{"users:manage"}) != "" {
		t.Fatal("unexpected self-management guard")
	}
	status, body := doReq(t, "PATCH", srv.URL+"/roles/um-self", map[string]any{
		"permissions": []string{"servers:read", "roles:manage"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("self edit to protected managerial role: want 403 got %d body=%s", status, body)
	}
	if !roleHasPermission(t, store, "um-self", "users:manage") {
		t.Fatal("role lost users:manage although the edit was refused")
	}

	// Retaining a protected grant does not authorize the delegate to edit the role.
	status, body = doReq(t, "PATCH", srv.URL+"/roles/um-self", map[string]any{
		"permissions": []string{"servers:read", "users:manage", "roles:manage"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("self edit keeping protected grants: want 403 got %d body=%s", status, body)
	}
}

// A role edit may not leave the install with no user who can manage users.
func TestRoles_UpdateKeepsAtLeastOneUserManager(t *testing.T) {
	srv, store, caller := testRoleAuthor(t, "roles:edit", "servers:read")
	seedRole(t, store, "um-last", "users:manage")
	seedUser(t, store, "um-last-user", "um-last", "")

	msg, err := userManagementGuard(pgGuardRequest(t, caller), db.Roles{Reader: store.DB}, "um-last", []string{"servers:read"})
	if err != nil || msg == "" {
		t.Fatalf("last user manager guard %q %v", msg, err)
	}
	status, body := doReq(t, "PATCH", srv.URL+"/roles/um-last", map[string]any{
		"permissions": []string{"servers:read"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("delegate editing the last user manager: want 403 got %d body=%s", status, body)
	}
	if !roleHasPermission(t, store, "um-last", "users:manage") {
		t.Fatal("role lost users:manage although the edit was refused")
	}
}

// Removing users:manage from a role is allowed while another user can
// still manage users.
func TestRoles_UpdateRemovesUserManagementWhenAnotherManagerRemains(t *testing.T) {
	srv, store := newRolesServer(t)
	seedRole(t, store, "um-shared", "users:manage")
	seedUser(t, store, "um-shared-user", "um-shared", "")
	seedUser(t, store, "um-shared-keeper", "admin", "")

	status, body := doReq(t, "PATCH", srv.URL+"/roles/um-shared", map[string]any{
		"permissions": []string{"servers:read"},
	})
	if status != http.StatusOK {
		t.Fatalf("edit with another user manager left: want 200 got %d body=%s", status, body)
	}
	if roleHasPermission(t, store, "um-shared", "users:manage") {
		t.Fatal("users:manage still on the role after an accepted edit")
	}
}

func TestRoles_PrimaryAdminRetainsManagerPermission(t *testing.T) {
	srv, store := newRolesServer(t)
	seedRole(t, store, "um-keep", "users:manage")
	seedUser(t, store, "um-managed", "um-keep", "")
	status, body := doReq(t, http.MethodPatch, srv.URL+"/roles/um-keep", map[string]any{
		"permissions": []string{"users:manage", "servers:read"},
	})
	if status != http.StatusOK || !roleHasPermission(t, store, "um-keep", "users:manage") ||
		!roleHasPermission(t, store, "um-keep", "servers:read") {
		t.Fatalf("keep user management: %d %s", status, body)
	}
}

func TestRoleEditCannotLeaveOnlyPendingManagers(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	seedRole(t, store, "active", "users:manage")
	pgBind(t, store, seedUser(t, store, "available", "active", "manager-password"), "active")
	pgBind(t, store, seedUser(t, store, "awaiting", "admin", ""), "admin")
	seedUser(t, store, "missing-binding", "admin", "manager-password")
	change := func() int {
		t.Helper()
		tx, err := store.BeginUserManagement(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		w := httptest.NewRecorder()
		h := roleHandler{db: store}
		if !h.replaceRolePermissions(w, pgGuardRequestContext(ctx, pgPrimaryAdmin()), tx, "active", []string{"servers:read"}, nil) {
			return w.Code
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return http.StatusOK
	}
	if status := change(); status != http.StatusConflict || !roleHasPermission(t, store, "active", "users:manage") {
		t.Fatalf("lost the last usable manager: %d", status)
	}
	pgBind(t, store, seedUser(t, store, "another", "admin", "another-password"), "admin")
	if status := change(); status != http.StatusOK || roleHasPermission(t, store, "active", "users:manage") {
		t.Fatalf("could not delegate to a usable manager: %d", status)
	}
}

func TestRoles_ConcurrentManagerGuardAfterAuthorization(t *testing.T) {
	store := newTestStore(t)
	// A persisted primary administrator would itself count as another
	// manager. Exercise the authorized write directly so the last-manager
	// refusal cannot be masked by either that account or the delegate gate.
	var managers []int64
	for _, name := range []string{"um-first", "um-second"} {
		seedRole(t, store, name, "users:manage")
		user := seedUser(t, store, name+"-user", name, "active-manager-password")
		pgBind(t, store, user, name)
		managers = append(managers, user)
	}
	write := func(role string, req *http.Request) int {
		tx, err := store.BeginUserManagement(req.Context())
		if err != nil {
			t.Errorf("begin: %v", err)
			return http.StatusInternalServerError
		}
		defer func() { _ = tx.Rollback() }()
		w := httptest.NewRecorder()
		h := roleHandler{db: store}
		if !h.replaceRolePermissions(w, req, tx, role, []string{"servers:read"}, nil) {
			return w.Code
		}
		if err := tx.Commit(); err != nil {
			t.Errorf("commit: %v", err)
			return http.StatusInternalServerError
		}
		return http.StatusOK
	}
	results := make(chan int, 2)
	for _, role := range []string{"um-first", "um-second"} {
		req := pgGuardRequest(t, pgPrimaryAdmin())
		go func() { results <- write(role, req) }()
	}
	a, b := <-results, <-results
	if (a != http.StatusOK || b != http.StatusBadRequest) && (b != http.StatusOK || a != http.StatusBadRequest) {
		t.Fatalf("want one accepted and one refused edit, got %d and %d", a, b)
	}
	if count, err := store.UserManagerCount(t.Context()); err != nil || count != 1 {
		t.Fatalf("remaining user managers = %d, err = %v", count, err)
	}
	state, err := store.ManagementState(t.Context(), store.DB)
	if err != nil || state.OnlyManager(managers[0]) == state.OnlyManager(managers[1]) {
		t.Fatalf("expected one usable manager after concurrent edits: %v", err)
	}
}

// Last user manager survives concurrent role edits that both try to drop
// users:manage from their respective roles (each granting it); without
// serialization, both requests would pass the guard before either writes.
func TestRoles_LastUserManagerSurvivesConcurrentRoleEdits(t *testing.T) {
	srv, store, _ := testRoleAuthor(t, "roles:edit", "servers:read")
	// Two custom roles, each granting users:manage, each held by one user
	// (the only two managers).
	seedRole(t, store, "um-a", "users:manage")
	seedRole(t, store, "um-b", "users:manage")
	pgBind(t, store, seedUser(t, store, "um-user-a", "um-a", "manager-a-password"), "um-a")
	pgBind(t, store, seedUser(t, store, "um-user-b", "um-b", "manager-b-password"), "um-b")

	var wg sync.WaitGroup
	var statusA, statusB int
	wg.Add(2)
	go func() {
		defer wg.Done()
		s, _ := doReq(t, "PATCH", srv.URL+"/roles/um-a", map[string]any{
			"permissions": []string{"servers:read"},
		})
		statusA = s
	}()
	go func() {
		defer wg.Done()
		s, _ := doReq(t, "PATCH", srv.URL+"/roles/um-b", map[string]any{
			"permissions": []string{"servers:read"},
		})
		statusB = s
	}()
	wg.Wait()

	// Each delegated edit must reject a protected active assignee under the writer lock.
	if statusA != http.StatusForbidden || statusB != http.StatusForbidden {
		t.Fatalf("concurrent edits removing protected grants: want two refusals, got statusA=%d statusB=%d", statusA, statusB)
	}

	// Neither refusal can have changed a manager's role.
	count, err := store.UserManagerCount(t.Context())
	if err != nil {
		t.Fatalf("UserManagerCount: %v", err)
	}
	if count != 2 {
		t.Fatalf("remaining managers = %d, want both", count)
	}
}
