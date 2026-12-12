package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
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
