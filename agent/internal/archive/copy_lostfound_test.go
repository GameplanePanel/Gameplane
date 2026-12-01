package archive

import (
	"os"
	"path/filepath"
	"testing"
)

// An ext4 volume has a root-owned lost+found at its top. A restore running as
// the game UID cannot remove it, so the copy keeps the target's lost+found and
// never copies a staged one from another filesystem.
func TestCopyVolumeKeepsTargetLostAndFound(t *testing.T) {
	root := stagedVolume(t, "world")
	staged := filepath.Join(root, "volumes", "world")
	if err := os.MkdirAll(filepath.Join(staged, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "lost+found", "#12"), []byte("staged"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dst, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "lost+found", "#7"), []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := copyVolume(staged, dst); err != nil {
		t.Fatalf("copyVolume: %v", err)
	}

	if got, err := os.ReadFile(filepath.Join(dst, "lost+found", "#7")); err != nil || string(got) != "target" {
		t.Fatalf("target lost+found was not kept: %q %v", got, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "lost+found", "#12")); !os.IsNotExist(err) {
		t.Fatalf("staged lost+found entry was copied (Lstat err %v)", err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("other target data was not cleared (Lstat err %v)", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "a.txt")); err != nil || string(got) != "new" {
		t.Fatalf("staged data was not copied: %q %v", got, err)
	}
}

// A nested directory that happens to be named lost+found is game data and is
// copied like any other.
func TestCopyVolumeCopiesNestedLostAndFound(t *testing.T) {
	root := stagedVolume(t, "world")
	staged := filepath.Join(root, "volumes", "world")
	if err := os.MkdirAll(filepath.Join(staged, "sub", "lost+found"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staged, "sub", "lost+found", "item"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	if err := copyVolume(staged, dst); err != nil {
		t.Fatalf("copyVolume: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, "sub", "lost+found", "item")); err != nil || string(got) != "x" {
		t.Fatalf("nested lost+found not copied: %q %v", got, err)
	}
}
