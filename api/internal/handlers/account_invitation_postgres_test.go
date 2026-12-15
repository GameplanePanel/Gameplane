//go:build postgres

package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestPostgresAtomicInvitation(t *testing.T) {
	atomicInvitationCases(t, newPostgresHandlerStore(t))
}

func TestPostgresAccountEnrollment(t *testing.T) {
	accountEnrollmentCases(t, newPostgresHandlerStore(t))
}

func TestPostgresWorkloadScopePreview(t *testing.T) {
	t.Run("mixed scope and visibility", func(t *testing.T) { scopePreviewCases(t, newPostgresHandlerStore(t)) })
	t.Run("receipt lifecycle", func(t *testing.T) { scopeReceiptLifecycle(t, newPostgresHandlerStore(t)) })
}

func newPostgresHandlerStore(t *testing.T) *db.Store {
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
	var suffix [6]byte
	if _, err = rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	schema := "gp_handlers_" + hex.EncodeToString(suffix[:])
	if _, err = admin.DB.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.DB.ExecContext(context.WithoutCancel(t.Context()), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	if strings.Contains(dsn, "://") {
		sep := "?"
		if strings.Contains(dsn, "?") {
			sep = "&"
		}
		dsn += sep + "search_path=" + schema
	} else {
		dsn += " search_path=" + schema
	}
	store, err := db.Open(t.Context(), "postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}
