//go:build postgres && unix

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/controlplane"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// panelKeyPostgres returns a migrated store in a schema of its own and the DSN
// that reaches the same schema, which is how rotate-panel-key gets to it.
func panelKeyPostgres(t *testing.T) (*db.Store, string) {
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
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	schema := "gp_panel_key_" + hex.EncodeToString(suffix[:])
	if _, err := admin.DB.ExecContext(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.DB.ExecContext(context.WithoutCancel(t.Context()), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	switch {
	case !strings.Contains(dsn, "://"):
		dsn += " search_path=" + schema
	case strings.Contains(dsn, "?"):
		dsn += "&search_path=" + schema
	default:
		dsn += "?search_path=" + schema
	}
	store, err := db.Open(t.Context(), "postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store, dsn
}

// The command a standalone panel's owner runs after stopping the API: on
// PostgreSQL it must keep every stored credential readable with the new key
// and retire the old one (spec 055, FR-031).
func TestPostgresRotatePanelKeyCommandKeepsCredentials(t *testing.T) {
	store, dsn := panelKeyPostgres(t)
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.key")
	newPath := filepath.Join(dir, "new.key")
	client, err := controlplane.New(t.Context(), store, oldPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"provider", "cluster-kubeconfig"} {
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, StringData: map[string]string{"token": "private-" + name}}
		if _, err := client.Secrets("panel").Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GAMEPLANE_DB_DRIVER", "postgres")
	t.Setenv("GAMEPLANE_DB_DSN", dsn)
	args := []string{"--old-key-file=" + oldPath, "--new-key-file=" + newPath}
	if err := rotatePanelKey(t.Context(), args); err != nil {
		t.Fatal(err)
	}
	rotated, err := controlplane.New(t.Context(), store, newPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"provider", "cluster-kubeconfig"} {
		secret, err := rotated.Secrets("panel").Get(t.Context(), name, metav1.GetOptions{})
		if err != nil || string(secret.Data["token"]) != "private-"+name {
			t.Fatalf("rotation lost credential %s: %v", name, err)
		}
	}
	if _, err := controlplane.New(t.Context(), store, oldPath); err == nil {
		t.Fatal("the retired key still opens the store")
	}
	// The same request again reports the finished rotation and changes nothing.
	if err := rotatePanelKey(t.Context(), args); err != nil {
		t.Fatalf("repeating a finished rotation: %v", err)
	}
	if _, err := controlplane.New(t.Context(), store, newPath); err != nil {
		t.Fatalf("new key after the repeated request: %v", err)
	}
}

// A rotation that cannot get its replacement key leaves the old key in use.
func TestPostgresRotatePanelKeyMissingReplacementKeepsOldKey(t *testing.T) {
	store, dsn := panelKeyPostgres(t)
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.key")
	newPath := filepath.Join(dir, "external", "new.key")
	client, err := controlplane.New(t.Context(), store, oldPath)
	if err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "provider"}, StringData: map[string]string{"token": "private-test-token"}}
	if _, err := client.Secrets("panel").Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAMEPLANE_DB_DRIVER", "postgres")
	t.Setenv("GAMEPLANE_DB_DSN", dsn)
	args := []string{"--old-key-file=" + oldPath, "--new-key-file=" + newPath, "--new-key-provisioned"}
	if err := rotatePanelKey(t.Context(), args); err == nil {
		t.Fatal("rotated to a provisioned key that does not exist")
	}
	kept, err := controlplane.New(t.Context(), store, oldPath)
	if err != nil {
		t.Fatalf("failed rotation retired the old key: %v", err)
	}
	got, err := kept.Secrets("panel").Get(t.Context(), "provider", metav1.GetOptions{})
	if err != nil || string(got.Data["token"]) != "private-test-token" {
		t.Fatalf("failed rotation lost the credential: %v", err)
	}
}
