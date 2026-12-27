package db

import (
	"testing"
)

func newRBACStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.Context(), "sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return s
}

func insertUser(t *testing.T, s *Store, username, role string) int64 {
	t.Helper()
	res, err := s.DB.ExecContext(t.Context(), `INSERT INTO users(username, role) VALUES (?, ?)`, username, role)
	if err != nil {
		t.Fatalf("insert user %q: %v", username, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		t.Fatalf("last insert id: %v", err)
	}
	return id
}

func assertBindingCluster(t *testing.T, s *Store, uid int64, cluster, ns, wantRole string) {
	t.Helper()
	var got string
	err := s.DB.QueryRowContext(t.Context(),
		`SELECT role_name FROM user_role_bindings WHERE user_id = ? AND cluster = ? AND namespace = ?`, uid, cluster, ns).Scan(&got)
	if err != nil {
		t.Fatalf("binding for cluster=%q ns=%q missing: %v", cluster, ns, err)
	}
	if got != wantRole {
		t.Fatalf("cluster=%q ns=%q role=%q, want %q", cluster, ns, got, wantRole)
	}
}

func TestSetClusterRoleBinding(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	uid := insertUser(t, s, "alice", "viewer")

	// A pre-existing per-namespace binding must survive cluster repointing.
	if _, err := s.DB.ExecContext(ctx,
		`INSERT INTO user_role_bindings(user_id, role_name, cluster, namespace) VALUES (?, 'operator', 'local', 'team-a')`, uid); err != nil {
		t.Fatalf("seed ns binding: %v", err)
	}

	if err := s.SetClusterRoleBinding(ctx, nil, uid, "local", "operator"); err != nil {
		t.Fatalf("set: %v", err)
	}
	assertBindingCluster(t, s, uid, "local", "*", "operator")

	// Repointing replaces only the cluster ("*") binding.
	if err := s.SetClusterRoleBinding(ctx, nil, uid, "local", "admin"); err != nil {
		t.Fatalf("repoint: %v", err)
	}
	assertBindingCluster(t, s, uid, "local", "*", "admin")

	var nStar int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_role_bindings WHERE user_id = ? AND cluster = ? AND namespace = '*'`, uid, "local").Scan(&nStar); err != nil {
		t.Fatalf("count: %v", err)
	}
	if nStar != 1 {
		t.Fatalf("want exactly 1 cluster binding, got %d", nStar)
	}
	// The team-a binding is untouched.
	assertBindingCluster(t, s, uid, "local", "team-a", "operator")
}

func TestSetClusterRoleBinding_InTx(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	uid := insertUser(t, s, "bob", "viewer")

	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if err := s.SetClusterRoleBinding(ctx, tx, uid, "local", "admin"); err != nil {
		t.Fatalf("set in tx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	assertBindingCluster(t, s, uid, "local", "*", "admin")
}

func TestDeleteUserBindings(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	uid := insertUser(t, s, "carol", "operator")
	for _, b := range []struct{ cluster, role, ns string }{{"local", "operator", "*"}, {"local", "viewer", "team-a"}} {
		if _, err := s.DB.ExecContext(ctx,
			`INSERT INTO user_role_bindings(user_id, role_name, cluster, namespace) VALUES (?, ?, ?, ?)`,
			uid, b.role, b.cluster, b.ns); err != nil {
			t.Fatalf("seed binding: %v", err)
		}
	}
	if err := s.DeleteUserBindings(ctx, nil, uid); err != nil {
		t.Fatalf("delete: %v", err)
	}
	var n int
	if err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_role_bindings WHERE user_id = ?`, uid).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 0 {
		t.Fatalf("want 0 bindings after delete, got %d", n)
	}
}

func TestRoleExists(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	if ok, err := s.RoleExists(ctx, "admin"); err != nil || !ok {
		t.Fatalf("admin exists = %v, err = %v", ok, err)
	}
	if ok, err := s.RoleExists(ctx, "ghost"); err != nil || ok {
		t.Fatalf("ghost exists = %v, err = %v", ok, err)
	}
}

func TestRoleGrantsUserManagement(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	for _, tc := range []struct {
		role string
		want bool
	}{
		{"admin", true},     // holds the "*" wildcard
		{"operator", false}, // no users:manage
		{"viewer", false},
	} {
		got, err := s.RoleGrantsUserManagement(ctx, tc.role)
		if err != nil {
			t.Fatalf("%s: %v", tc.role, err)
		}
		if got != tc.want {
			t.Errorf("%s grants user management = %v, want %v", tc.role, got, tc.want)
		}
	}
}

func TestUserManagesUsersAndManagerCount(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	adminID := insertUser(t, s, "root", "admin")
	viewerID := insertUser(t, s, "view", "viewer")

	if ok, err := s.UserManagesUsers(ctx, adminID); err != nil || !ok {
		t.Fatalf("admin manages users = %v, err = %v", ok, err)
	}
	if ok, err := s.UserManagesUsers(ctx, viewerID); err != nil || ok {
		t.Fatalf("viewer manages users = %v, err = %v", ok, err)
	}
	n, err := s.UserManagerCount(ctx)
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != 1 {
		t.Fatalf("user-manager count = %d, want 1 (admin only)", n)
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", adminID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.UserManagesUsers(ctx, adminID); err != nil || ok {
		t.Fatalf("suspended administrator manages users = %v, err = %v", ok, err)
	}
	if n, err := s.UserManagerCount(ctx); err != nil || n != 0 {
		t.Fatalf("managers with suspended administrator = %d, err = %v", n, err)
	}
	if n, err := s.UserManagerCountExcludingRole(ctx, "viewer"); err != nil || n != 0 {
		t.Fatalf("managers outside viewer with suspended administrator = %d, err = %v", n, err)
	}
}

func TestCustomWildcardIsNotAUserManager(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO roles(name,builtin) VALUES ('custom-star',0)"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES ('custom-star','*')"); err != nil {
		t.Fatal(err)
	}
	uid := insertUser(t, s, "wildcard-user", "custom-star")
	if yes, err := s.RoleGrantsUserManagement(ctx, "custom-star"); err != nil || yes {
		t.Fatalf("wildcard role grants manager: %v, %v", yes, err)
	}
	if yes, err := s.UserManagesUsers(ctx, uid); err != nil || yes {
		t.Fatalf("wildcard account manages users: %v, %v", yes, err)
	}
	if n, err := s.UserManagerCount(ctx); err != nil || n != 0 {
		t.Fatalf("wildcard account counted: %d, %v", n, err)
	}
	if n, err := s.UserManagerCountExcludingRole(ctx, "admin"); err != nil || n != 0 {
		t.Fatalf("wildcard account counted outside admin: %d, %v", n, err)
	}
}

func TestRBACReads_ClosedDB(t *testing.T) {
	s := newRBACStore(t)
	ctx := t.Context()
	_ = s.Close() // every query/exec below now fails

	if err := s.SetClusterRoleBinding(ctx, nil, 1, "local", "admin"); err == nil {
		t.Error("SetClusterRoleBinding: want error on closed DB")
	}
	if err := s.DeleteUserBindings(ctx, nil, 1); err == nil {
		t.Error("DeleteUserBindings: want error on closed DB")
	}
	if _, err := s.RoleExists(ctx, "admin"); err == nil {
		t.Error("RoleExists: want error on closed DB")
	}
	if _, err := s.RoleGrantsUserManagement(ctx, "admin"); err == nil {
		t.Error("RoleGrantsUserManagement: want error on closed DB")
	}
	if _, err := s.UserManagesUsers(ctx, 1); err == nil {
		t.Error("UserManagesUsers: want error on closed DB")
	}
	if _, err := s.UserManagerCount(ctx); err == nil {
		t.Error("UserManagerCount: want error on closed DB")
	}
}
