package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestResetRefusesUnusableBackupEvenWithMatchingDigest(t *testing.T) {
	live := sqliteStreamStore(t)
	var dsn string
	var index int
	var name string
	if err := live.DB.QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&index, &name, &dsn); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "backup")
	check := func(store *db.Store, file string, f reset.Fence, wantOK bool) {
		t.Helper()
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(data)
		f.BackupSHA256 = hex.EncodeToString(hash[:])
		_, err = verifyResetBackup(t.Context(), file, dsn, store, f, nil)
		if (err == nil) != wantOK {
			t.Fatalf("driver %s, expected valid=%v: %v", store.Driver, wantOK, err)
		}
	}
	for _, raw := range []string{"x", "SQLite format 3\x00", "PGDMP\x01"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		check(live, path, reset.Fence{}, false)
		check(&db.Store{Driver: "postgres"}, path, reset.Fence{}, false)
	}
	check(live, dsn, reset.Fence{}, false)
	copyPath := filepath.Join(t.TempDir(), "copy.db")
	if _, err := live.DB.ExecContext(t.Context(), "VACUUM INTO ?", copyPath); err != nil {
		t.Fatal(err)
	}
	check(live, copyPath, reset.Fence{AuditID: 42}, false)
	check(live, copyPath, reset.Fence{AuditHash: "wrong"}, false)
	check(live, copyPath, reset.Fence{}, true)
}

func TestPostgresBackupRequiresFencedAuditHead(t *testing.T) {
	const data = "COPY panel.schema_migrations (applied_at, version) FROM stdin;\n" +
		"now\t028.sql\nthen\t025.sql\n\\.\n" +
		"COPY panel.audit_events (hash, reason, id) FROM stdin;\n" +
		"latest\tline\\nwith\\ttabs\t42\nolder\t\\N\t40\n\\.\n"
	fence := reset.Fence{AuditID: 42, AuditHash: "latest"}
	for _, tc := range []struct {
		name, copy string
		valid      bool
	}{
		{"matching with unordered rows", data, true},
		{"different installation", strings.Replace(data, "latest", "other", 1), false},
		{"older audit position", strings.Replace(data, "42", "41", 1), false},
		{"newer audit position", strings.Replace(data, "40", "43", 1), false},
		{"stale migration", strings.Replace(data, "028", "027", 1), false},
		{"different schema", strings.Replace(data, "panel.", "unrelated.", 1), false},
		{"incomplete table", strings.TrimSuffix(data, "\\.\n"), false},
		{"legacy table markers only", "-- TABLE DATA audit_events schema_migrations\n", false},
		{"ambiguous backup", data + data, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkPostgresCopy(strings.NewReader(tc.copy), "panel", "028.sql", fence)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
		})
	}
	if err := checkPostgresCopy(strings.NewReader(data), "panel", "", fence); err != nil {
		t.Fatalf("idempotent activation with newer live migrations: %v", err)
	}
}

func TestSQLiteAccessResetHoldsExclusiveLock(t *testing.T) {
	ctx := t.Context()
	dsn := "file:" + filepath.Join(t.TempDir(), "panel.db") + "?_pragma=busy_timeout(1)"
	writer, err := db.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := writer.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	other, err := db.Open(ctx, "sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if err := verifyDatabaseDrained(ctx, writer); err != nil {
		t.Fatal(err)
	}
	var n int
	const query = "SELECT COUNT(*) FROM user_role_bindings"
	if err := other.DB.QueryRowContext(ctx, query).Scan(&n); err == nil {
		t.Fatal("another API could read bindings while the upgrade held the lock")
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := other.DB.QueryRowContext(ctx, query).Scan(&n); err != nil {
		t.Fatalf("writer did not release the maintenance lock: %v", err)
	}
}
