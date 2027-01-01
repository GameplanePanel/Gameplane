package archive

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// A run that finds a touched journal rolls back first: a broken build marker
// left by the cut-off run must not hide the touched volume.
func TestSafeCopyRollsBackBeforeTheBuildCheck(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	stageSafetyVolume(t, staging, "primary")
	savedVolume(t, staging, "primary")
	partialTarget(t, targets, "primary", "new.txt")
	if err := os.WriteFile(filepath.Join(targets, "primary", ".gameplane-build-id"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	writeSafetyJournal(t, staging, journal{Version: journalVersion, Run: runCopying, Volumes: []journalVolume{
		{Name: "primary", State: volReplacing},
	}})
	env := safetyEnv(staging, "primary")
	code, res := runSafeCopy(t, func(k string) string {
		if k == "ARCHIVE_SOURCE_GAME_BUILD" {
			return "marker:build-a"
		}
		return env(k)
	}, targets)
	if code != 1 || res.SafetyCopy != safetyRolledBack || !slices.Equal(res.RestoredVolumes, []string{"primary"}) {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	requireOldTarget(t, filepath.Join(targets, "primary"), "primary")
}

// A fresh run still refuses another installed build before any change.
func TestSafeCopyFreshRunChecksTheBuild(t *testing.T) {
	staging, targets := t.TempDir(), t.TempDir()
	safetyTarget(t, targets, "primary")
	stageSafetyVolume(t, staging, "primary")
	if err := os.WriteFile(filepath.Join(targets, "primary", ".gameplane-build-id"), []byte("build-b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := safetyEnv(staging, "primary")
	code, res := runSafeCopy(t, func(k string) string {
		if k == "ARCHIVE_SOURCE_GAME_BUILD" {
			return "marker:build-a"
		}
		return env(k)
	}, targets)
	if code != 1 || res.SafetyCopy != safetyRemoved || !strings.Contains(res.Error, "differs from archive build") {
		t.Fatalf("exit code %d, termination = %+v", code, res)
	}
	if b, err := os.ReadFile(filepath.Join(targets, "primary", ".gameplane-build-id")); err != nil || string(b) != "build-b\n" {
		t.Fatalf("build marker changed: %q, %v", b, err)
	}
	requireNoSafetyFolder(t, staging)
}

// A server tree keeps its named pipes and leaves its sockets out; an uploaded
// tree still refuses both.
func TestCopyServerTreeKeepsPipesAndLeavesOutSockets(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "save.dat"), []byte("save"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(src, "console"), 0o620); err != nil {
		t.Fatal(err)
	}
	// Mkfifo applies the umask; set the mode the copy must keep.
	if err := os.Chmod(filepath.Join(src, "console"), 0o620); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mknod(filepath.Join(src, "game.sock"), unix.S_IFSOCK|0o600, 0); err != nil {
		t.Fatal(err)
	}
	srcRoot, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srcRoot.Close() }()
	dstRoot, err := os.OpenRoot(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dstRoot.Close() }()

	if err := copyServerTree(srcRoot, dstRoot); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(filepath.Join(dst, "console"))
	if err != nil || info.Mode()&os.ModeNamedPipe == 0 || info.Mode().Perm() != 0o620 {
		t.Fatalf("console = %v, %v; want a named pipe with mode 0620", info, err)
	}
	if _, err := os.Lstat(filepath.Join(dst, "game.sock")); !os.IsNotExist(err) {
		t.Errorf("the socket was copied: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(dst, "save.dat")); err != nil || string(b) != "save" {
		t.Errorf("save.dat = %q, %v", b, err)
	}

	// The pipe is already there: recreating it fails.
	if err := copyServerTree(srcRoot, dstRoot); err == nil || !strings.Contains(err.Error(), "named pipe") {
		t.Errorf("copy over an existing pipe = %v, want a named pipe error", err)
	}
	other, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if err := copyTree(srcRoot, other, true); err == nil || !strings.Contains(err.Error(), "unsupported file type") {
		t.Errorf("uploaded tree copy = %v, want unsupported file type", err)
	}
}

// A saved entry the worker cannot open is reported, so the run stops before
// any target changes.
func TestCheckReadableReportsAnUnreadableEntry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens any file")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "locked.dat"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "locked.dat"), 0o040); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := checkReadable(root); err == nil || !strings.Contains(err.Error(), `"locked.dat" is not readable`) {
		t.Fatalf("checkReadable = %v", err)
	}
	if err := os.Chmod(filepath.Join(dir, "locked.dat"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkReadable(root); err != nil {
		t.Fatalf("checkReadable of a readable tree = %v", err)
	}
}
