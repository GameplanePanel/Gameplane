//go:build postgres

package db_test

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestPostgresAccessCutover(t *testing.T) {
	store := db.NewAccessUpgradeSchema(t)
	// Reuse the pgx statement cache across dry run, rollback and activation.
	// Migration 029 rewrites user_role_bindings on the same connection.
	store.DB.SetMaxOpenConns(1)
	store.DB.SetMaxIdleConns(1)
	service := os.Getenv("GAMEPLANE_TEST_POSTGRES_CONTAINER")
	if service == "" {
		t.Skip("CI database service container required for pg_dump / pg_restore rehearsal")
	}
	if !regexp.MustCompile("^[a-f0-9]{12,64}$").MatchString(service) {
		t.Fatal("invalid database service container ID")
	}
	var schema string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT current_schema()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile("^gp_test_[a-f0-9]{12}$").MatchString(schema) {
		t.Fatal("refuse restoration outside the isolated test schema")
	}
	rehearseAccessCutover(t, store, func() func() *db.Store {
		cmd := exec.CommandContext(t.Context(), "docker", "exec", service, "pg_dump", "-U", "postgres", "-d", "gameplane_test", "-Fc", "-n", schema)
		archive, err := cmd.Output()
		if err != nil || len(archive) == 0 {
			t.Fatalf("pg_dump: %v", err)
		}
		return func() *db.Store {
			if _, err := store.DB.ExecContext(t.Context(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
				t.Fatal(err)
			}
			restore := exec.CommandContext(t.Context(), "docker", "exec", "-i", service, "pg_restore", "--exit-on-error", "-U", "postgres", "-d", "gameplane_test")
			restore.Stdin = bytes.NewReader(archive)
			if msg, err := restore.CombinedOutput(); err != nil {
				t.Fatalf("pg_restore: %v %s", err, msg)
			}
			return store
		}
	})
}
