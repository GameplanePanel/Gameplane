package db

import (
	"errors"
	"strings"
	"testing"
)

// A schema_migrations row this binary does not ship means a newer API migrated
// the database. Migrate must refuse it on SQLite, name the version, and leave
// the database unchanged; AllowNewerSchema is the emergency override (DI-6).
func TestMigrate_RefusesNewerSchema(t *testing.T) {
	s, err := Open(t.Context(), "sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := s.DB.ExecContext(t.Context(),
		`INSERT INTO schema_migrations (version, applied_at) VALUES ('999_future.sql', '2026-01-01 00:00:00')`); err != nil {
		t.Fatalf("insert future version: %v", err)
	}

	err = s.Migrate(t.Context())
	if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("migrate err = %v; want ErrNewerSchema", err)
	}
	if !strings.Contains(err.Error(), "999_future.sql") {
		t.Fatalf("migrate err = %q; want the unknown version named", err)
	}

	s.AllowNewerSchema = true
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate with AllowNewerSchema: %v", err)
	}
}
