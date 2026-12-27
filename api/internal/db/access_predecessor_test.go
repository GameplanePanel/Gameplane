package db

import (
	"io/fs"
	"testing"
)

// PrepareAccessPredecessor builds the actual release schema through migration
// 028. Both database rehearsals enter through the real upgrade migration.
func PrepareAccessPredecessor(t *testing.T, s *Store) {
	t.Helper()
	PrepareAccessSchemaBefore(t, s, "029")
}

// PrepareAccessSchemaBefore stops before the named migration prefix.
func PrepareAccessSchemaBefore(t *testing.T, s *Store, next string) {
	t.Helper()
	ctx := t.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "CREATE TABLE schema_migrations(version TEXT PRIMARY KEY,applied_at TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	files, err := migrationFiles(migrations, s.Driver)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.name >= next {
			break
		}
		body, err := fs.ReadFile(migrations, file.path)
		if err != nil {
			t.Fatal(err)
		}
		if err := applyMigration(ctx, tx, file.name, string(body)); err != nil {
			t.Fatal(file.name, err)
		}
	}
	if next > "015" {
		if err := seedTelemetryState(ctx, tx, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
