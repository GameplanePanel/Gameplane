package archive

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// restrictDirForTest sets dir to mode and restores 0o700 at cleanup so the
// temporary directories can still be removed. Root ignores directory
// permissions, so the test is skipped when running as root.
func restrictDirForTest(t *testing.T, dir string, mode os.FileMode) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	if err := os.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

// An unlistable subfolder of the staged volume stops the measure walk, so
// copyVolume refuses in preflight and the target keeps its existing data.
// Covers: copy.go 182-183 (preflight error returned), 261-262 (measureStaged
// error returned from preflightVolume), 271-272 (walkErr returned from the
// measure walk), 289-290 (measureStaged wraps the walk error).
func TestCopyVolumeUnreadableStagedDirRefusedBeforeClear(t *testing.T) {
	root := stagedVolume(t, "world")
	vol := filepath.Join(root, "volumes", "world")
	restrictDirForTest(t, filepath.Join(vol, "sub"), 0)
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := copyVolume(vol, dst)
	if err == nil || !strings.Contains(err.Error(), "measure staged volume") || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("error = %v, want a measure refusal caused by permission", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "old.txt")); err != nil {
		t.Errorf("target cleared despite refusal: %v", err)
	}
}

// A target path that does not exist fails the statfs at the start of
// preflightVolume, before the staged tree is measured or the target cleared.
// Covers: copy.go 254-255.
func TestPreflightVolumeMissingTargetRefused(t *testing.T) {
	root := stagedVolume(t, "world")
	src, err := os.OpenRoot(filepath.Join(root, "volumes", "world"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	err = preflightVolume(src, filepath.Join(t.TempDir(), "absent"))
	if !errors.Is(err, unix.ENOENT) || !strings.Contains(err.Error(), "target mount") {
		t.Fatalf("error = %v, want a target mount ENOENT refusal", err)
	}
}

// An unlistable subfolder of the dropped top folder fails the link walk. The
// refusal happens before the target is cleared, so the data stays in place.
// Covers: copy.go 327-328 (walkErr returned from checkDroppedLinks' walk).
func TestCheckDroppedLinksUnreadableSubfolderRefused(t *testing.T) {
	staging := stagedTopFolder(t)
	folder := filepath.Join(staging, "unpacked", "volumes", "data", "world")
	restrictDirForTest(t, filepath.Join(folder, "region"), 0)
	err := checkDroppedLinks(folder)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("error = %v, want a permission refusal from the walk", err)
	}
}

// A subfolder that can be listed but not searched returns its entry names, but
// reading a symlink inside it fails. checkDroppedLinks reports that by name.
// Covers: copy.go 334-335 (Readlink error returned from checkDroppedLinks).
func TestCheckDroppedLinksUnsearchableLinkParentRefused(t *testing.T) {
	staging := stagedTopFolder(t)
	folder := filepath.Join(staging, "unpacked", "volumes", "data", "world")
	locked := filepath.Join(folder, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../level.dat", filepath.Join(locked, "lvl")); err != nil {
		t.Fatal(err)
	}
	restrictDirForTest(t, locked, 0o400)
	err := checkDroppedLinks(folder)
	if err == nil || !strings.Contains(err.Error(), "read symlink") || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("error = %v, want a read symlink permission refusal", err)
	}
}
