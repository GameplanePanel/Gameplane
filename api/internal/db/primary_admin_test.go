package db

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestUsablePrimaryAdminSQLiteReplicas(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "panel.db")
	open := func() *Store {
		t.Helper()
		s, err := Open(t.Context(), "sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	a, b := open(), open()
	if err := a.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkLastAdminAcrossReplicas(t, a, b)
}

func checkLastAdminAcrossReplicas(t *testing.T, a, b *Store) {
	t.Helper()
	ctx := t.Context()
	for i, name := range []string{"local-admin", "oidc-admin", "pending", "delegate", "wrong-issuer"} {
		id := i + 1
		role := "admin"
		if name == "delegate" {
			role = "helpdesk"
		}
		if name == "delegate" {
			if _, err := a.DB.ExecContext(ctx, "INSERT INTO roles(name) VALUES ('helpdesk')"); err != nil {
				t.Fatal(err)
			}
			if _, err := a.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name, permission) VALUES ('helpdesk','users:manage')"); err != nil {
				t.Fatal(err)
			}
		}
		hash := ""
		if name == "local-admin" || name == "delegate" {
			hash = "stored-password-hash"
		}
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO users(id,username,role,pw_hash) VALUES (?,?,?,?)", id, name, role, hash); err != nil {
			t.Fatal(err)
		}
		if err := a.SetClusterRoleBinding(ctx, nil, int64(id), "local", role); err != nil {
			t.Fatal(err)
		}
	}
	a.HelmOIDCIssuer, b.HelmOIDCIssuer = "https://trusted.example", "https://trusted.example"
	for id, issuer := range map[int]string{2: a.HelmOIDCIssuer, 5: "https://other.example"} {
		if _, err := a.DB.ExecContext(ctx, "INSERT INTO oidc_links(user_id,issuer,subject,email) VALUES (?,?,?,?)", id, issuer, "test", "admin@example.test"); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := a.UsablePrimaryAdminCount(ctx, a.DB); err != nil || n != 2 {
		t.Fatalf("usable primary admins = %d, %v; want two", n, err)
	}
	// Either replica may win. One removes the local sign-in method and the
	// other suspends the linked OIDC admin. Exactly one may commit.
	start := make(chan struct{})
	result := make(chan error, 2)
	for i, replica := range []*Store{a, b} {
		go func() {
			<-start
			result <- applyAdminChange(ctx, replica, i == 0)
		}()
	}
	close(start)
	var allowed, refused int
	for range 2 {
		switch err := <-result; {
		case err == nil:
			allowed++
		case errors.Is(err, ErrLastPrimaryAdmin):
			refused++
		default:
			t.Fatalf("concurrent changes: %v", err)
		}
	}
	if allowed != 1 || refused != 1 {
		t.Fatalf("committed=%d refused=%d", allowed, refused)
	}
	if n, err := b.UsablePrimaryAdminCount(ctx, b.DB); err != nil || n != 1 {
		t.Fatalf("remaining admins=%d, %v", n, err)
	}
}

func applyAdminChange(ctx context.Context, s *Store, disableLocal bool) error {
	tx, err := s.BeginUserManagement(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	before, err := s.UsablePrimaryAdminCount(ctx, tx)
	if err != nil {
		return err
	}
	if disableLocal {
		_, err = tx.ExecContext(ctx, `INSERT INTO config(key,value) VALUES ('auth','{"providers":[{"kind":"local","enabled":false}]}')
			ON CONFLICT(key) DO UPDATE SET value=excluded.value`)
	} else {
		_, err = tx.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=2")
	}
	if err != nil {
		return err
	}
	if err := s.PreservePrimaryAdmin(ctx, tx, before); err != nil {
		return err
	}
	return tx.Commit()
}
