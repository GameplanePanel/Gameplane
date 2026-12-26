//go:build postgres

package audit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestPostgresAuditRetention(t *testing.T) {
	retentionPrefixes(t, postgresAuditStores(t))
}

func TestPostgresAuditExportWindow(t *testing.T) {
	create := postgresAuditStores(t)
	checkExportWindow(t, create(t))
}

func postgresAuditStores(t *testing.T) func(*testing.T) *db.Store {
	t.Helper()
	dsn := os.Getenv("GAMEPLANE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("GAMEPLANE_TEST_POSTGRES_DSN not set")
	}
	admin, err := db.Open(t.Context(), "postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	return func(t *testing.T) *db.Store {
		t.Helper()
		ctx := t.Context()
		var suffix [8]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			t.Fatal(err)
		}
		schema := "gp_retention_" + hex.EncodeToString(suffix[:])
		if _, err := admin.DB.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := admin.DB.ExecContext(context.WithoutCancel(ctx), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
				t.Error(err)
			}
		})
		sep := " "
		if strings.Contains(dsn, "://") {
			sep = "?"
			if strings.Contains(dsn, "?") {
				sep = "&"
			}
		}
		store, err := db.Open(ctx, "postgres", dsn+sep+"search_path="+schema)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		return store
	}
}
