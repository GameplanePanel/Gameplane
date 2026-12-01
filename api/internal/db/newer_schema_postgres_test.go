//go:build postgres

package db

import (
	"errors"
	"strings"
	"testing"
)

// PostgreSQL parity for ErrNewerSchema (DI-6): see newer_schema_test.go.
func TestPostgres_MigrateRefusesNewerSchema(t *testing.T) {
	s := newPostgresStore(t)
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := s.DB.ExecContext(t.Context(),
		`INSERT INTO schema_migrations (version, applied_at) VALUES ('999_future.sql', '2026-01-01 00:00:00')`); err != nil {
		t.Fatalf("insert future version: %v", err)
	}

	err := s.Migrate(t.Context())
	if !errors.Is(err, ErrNewerSchema) || !strings.Contains(err.Error(), "999_future.sql") {
		t.Fatalf("migrate err = %v; want ErrNewerSchema naming 999_future.sql", err)
	}
	s.AllowNewerSchema = true
	if err := s.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate with AllowNewerSchema: %v", err)
	}
}
