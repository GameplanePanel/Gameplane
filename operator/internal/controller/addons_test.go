package controller

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-logr/logr"

	"github.com/GameplanePanel/gameplane/addon"
)

// writeAddonRecord puts a record in place the way a ConfigMap volume does: the
// whole folder at once, so a running reader never sees half a record.
func writeAddonRecord(t *testing.T, dir string, n addon.Name, data map[string]string) {
	t.Helper()
	staged := filepath.Join(t.TempDir(), string(n))
	if err := os.Mkdir(staged, 0o750); err != nil {
		t.Fatal(err)
	}
	for key, value := range data {
		if err := os.WriteFile(filepath.Join(staged, key), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeAddonRecord(t, dir, n)
	if err := os.Rename(staged, filepath.Join(dir, string(n))); err != nil {
		t.Fatal(err)
	}
}

// removeAddonRecord takes a record away in one step; it is fine when there is
// none.
func removeAddonRecord(t *testing.T, dir string, n addon.Name) {
	t.Helper()
	err := os.Rename(filepath.Join(dir, string(n)), filepath.Join(t.TempDir(), string(n)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestAddonReader_FollowsDNSAndNodeDiagnostics(t *testing.T) {
	dir := t.TempDir()
	writeAddonRecord(t, dir, addon.DNS, map[string]string{"version": "0.7.0", "schema": "1"})
	writeAddonRecord(t, dir, addon.NodeDiagnostics, map[string]string{
		"version": "0.7.0", "schema": "1", "namespace": "gameplane-diagnostics", "storageClass": "fast",
	})
	// The operator does not depend on SFTP, so its record is not followed.
	writeAddonRecord(t, dir, addon.SFTP, map[string]string{"version": "0.7.0", "schema": "1"})

	reader := NewAddonReader(dir, "0.7.0", logr.Discard())
	reader.Refresh()
	snapshot := reader.Snapshot()
	if len(snapshot) != 2 || snapshot[0].Name != addon.DNS || snapshot[1].Name != addon.NodeDiagnostics {
		t.Fatalf("Snapshot = %+v", snapshot)
	}
	if !reader.Get(addon.DNS).Usable() {
		t.Error("dns add-on not usable")
	}
	diagnostics := reader.Get(addon.NodeDiagnostics).Record.Diagnostics
	if diagnostics == nil || diagnostics.Namespace != "gameplane-diagnostics" || diagnostics.StorageClass != "fast" {
		t.Errorf("node diagnostics record = %+v", diagnostics)
	}
	if reader.Get(addon.SFTP).Installed {
		t.Error("sftp add-on followed by the operator")
	}
}

func TestAddonReader_DirFromEnvironment(t *testing.T) {
	dir := t.TempDir()
	writeAddonRecord(t, dir, addon.DNS, map[string]string{"version": "0.7.0", "schema": "1"})
	t.Setenv("GAMEPLANE_ADDONS_DIR", dir)
	reader := NewAddonReader("", "0.7.0", logr.Discard())
	reader.Refresh()
	if !reader.Get(addon.DNS).Installed {
		t.Error("GAMEPLANE_ADDONS_DIR not used")
	}
}

func TestAddonReader_RunsOnEveryReplicaUntilStopped(t *testing.T) {
	dir := t.TempDir()
	reader := NewAddonReader(dir, "0.7.0", logr.Discard())
	if reader.NeedLeaderElection() {
		t.Fatal("the add-on reader must run on every replica, not only on the leader")
	}
	reader.SetInterval(5 * time.Millisecond)
	changes := reader.Subscribe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- reader.Start(ctx) }()

	writeAddonRecord(t, dir, addon.DNS, map[string]string{"version": "0.7.0", "schema": "1"})
	select {
	case <-changes:
	case <-time.After(10 * time.Second):
		t.Fatal("the installed add-on was not noticed")
	}
	removeAddonRecord(t, dir, addon.DNS)
	select {
	case <-changes:
	case <-time.After(10 * time.Second):
		t.Fatal("the removed add-on was not noticed")
	}
	if reader.Get(addon.DNS).Installed {
		t.Error("dns still installed after its record went")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Start returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Start did not return when its context ended")
	}
}
