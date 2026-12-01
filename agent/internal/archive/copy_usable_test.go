package archive

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// The pool replays the replacement in order: a target's freed space is added
// only when its own turn comes, so a volume cannot borrow space that a later
// target frees (F10). Statfs reports 2 usable blocks and 2 free inodes.
func TestFilesystemPoolReplaysReplacementOrder(t *testing.T) {
	st := unix.Statfs_t{Bsize: 4096, Blocks: 100, Bavail: 2, Files: 100, Ffree: 2}
	big := volumeNeed{blocks: 5, entries: 1}
	small := volumeNeed{blocks: 1, entries: 1}
	// The large volume first: its own target frees 1 block, so 3 are usable.
	if err := newFilesystemPool(st).take(big, targetUse{blocks: 1}); err == nil || !strings.Contains(err.Error(), "blocks") {
		t.Fatalf("error = %v, want a block refusal although a later target frees more", err)
	}
	// The other order fits: 2 + 10 - 1 leaves 11, and 11 + 1 covers 5.
	pool := newFilesystemPool(st)
	if err := pool.take(small, targetUse{blocks: 10}); err != nil {
		t.Fatalf("small volume refused: %v", err)
	}
	if err := pool.take(big, targetUse{blocks: 1}); err != nil {
		t.Fatalf("large volume refused after the larger target was cleared: %v", err)
	}
	if pool.blocks != 7 {
		t.Fatalf("pool blocks = %d, want 7 left", pool.blocks)
	}
	// Inodes follow the same rule.
	if err := newFilesystemPool(st).take(volumeNeed{entries: 4}, targetUse{inodes: 1}); err == nil || !strings.Contains(err.Error(), "inodes") {
		t.Fatalf("error = %v, want an inode refusal", err)
	}
	// A filesystem reporting no inodes gets no inode check.
	noInodes := st
	noInodes.Files, noInodes.Ffree = 0, 0
	if err := newFilesystemPool(noInodes).take(volumeNeed{entries: 1 << 20}, targetUse{}); err != nil {
		t.Fatalf("filesystem without inodes refused: %v", err)
	}
}

// measureTarget counts the allocated blocks and inodes clearDir frees: a hard
// link counts once, and the filesystem's lost+found at the root is left out.
func TestMeasureTargetCountsWhatClearingFrees(t *testing.T) {
	dir := t.TempDir()
	// Non-zero content: a compressing filesystem may allocate no blocks for zeros.
	data := bytes.Repeat([]byte{0xA5}, 8192)
	if err := os.WriteFile(filepath.Join(dir, "a.bin"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "a.bin"), filepath.Join(dir, "b.bin")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "lost+found"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lost+found", "orphan"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	use, err := measureTarget(root, 512)
	if err != nil {
		t.Fatal(err)
	}
	if use.inodes != 1 {
		t.Fatalf("inodes = %d, want 1 (a.bin and its hard link b.bin; lost+found left out)", use.inodes)
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(dir, "a.bin"), &st); err != nil {
		t.Fatal(err)
	}
	// st_blocks is in 512-byte units, so a.bin alone, counted once, is st.Blocks.
	if want := uint64(st.Blocks); use.blocks != want {
		t.Fatalf("blocks = %d, want %d (a.bin once; b.bin and lost+found left out)", use.blocks, want)
	}
	var dirSt unix.Stat_t
	if err := unix.Stat(dir, &dirSt); err != nil {
		t.Fatal(err)
	}
	if use.dev != dirSt.Dev {
		t.Fatalf("dev = %d, want the target's device %d", use.dev, dirSt.Dev)
	}
	if _, err := measureTarget(root, 0); err == nil {
		t.Fatal("zero block size accepted")
	}
}

// A target that cannot be read is refused before anything is cleared: the
// space it would free is unknown (F10).
func TestCopyVolumeUnreadableTargetRefusedBeforeClear(t *testing.T) {
	root := stagedVolume(t, "world")
	dst := t.TempDir()
	if err := os.WriteFile(filepath.Join(dst, "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dst, "locked")
	if err := os.Mkdir(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	restrictDirForTest(t, locked, 0)
	err := copyVolume(filepath.Join(root, "volumes", "world"), dst)
	if err == nil || !strings.Contains(err.Error(), "measure target mount") {
		t.Fatalf("error = %v, want a target measure refusal", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "old.txt")); err != nil {
		t.Errorf("target cleared despite refusal: %v", err)
	}
}

// A volume that fails while it is being copied is reported under its name,
// and is not listed as copied (F10).
func TestCopyVolumesReportsCopyFailureByName(t *testing.T) {
	root := stagedVolume(t, "world")
	if err := unix.Mkfifo(filepath.Join(root, "volumes", "world", "pipe"), 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	targets := t.TempDir()
	if err := os.MkdirAll(filepath.Join(targets, "world"), 0o755); err != nil {
		t.Fatal(err)
	}
	copied, err := copyVolumes(root, targets, []string{"world"})
	if err == nil || !strings.Contains(err.Error(), `volume "world"`) || !strings.Contains(err.Error(), "unsupported file type") {
		t.Fatalf("error = %v, want the copy failure named for world", err)
	}
	if len(copied) != 0 {
		t.Errorf("copied = %v, want none", copied)
	}
}

// A later volume too large for its target is refused before the earlier,
// valid volume is touched (F10).
func TestCopyVolumesRefusesOversizedLaterVolumeBeforeTouchingAny(t *testing.T) {
	root := stagedVolume(t, "world")
	big := filepath.Join(root, "volumes", "big")
	if err := os.MkdirAll(big, 0o755); err != nil {
		t.Fatal(err)
	}
	targets := t.TempDir()
	var fsst unix.Statfs_t
	if err := unix.Statfs(targets, &fsst); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"world", "big"} {
		if err := os.MkdirAll(filepath.Join(targets, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(targets, "world", "old.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(big, "huge.bin"))
	if err != nil {
		t.Fatal(err)
	}
	// Sparse, one block larger than the whole target filesystem: measured by
	// size, so it cannot fit, yet it stays within every filesystem's file limit.
	if err := f.Truncate(int64(fsst.Blocks)*fsst.Bsize + fsst.Bsize); err != nil {
		_ = f.Close()
		t.Skipf("cannot create the sparse file here: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	copied, err := copyVolumes(root, targets, []string{"world", "big"})
	if err == nil || !strings.Contains(err.Error(), `"big"`) || !strings.Contains(err.Error(), "blocks") {
		t.Fatalf("error = %v, want a block refusal for big", err)
	}
	if len(copied) != 0 {
		t.Errorf("copied = %v, want none", copied)
	}
	if _, err := os.Stat(filepath.Join(targets, "world", "old.txt")); err != nil {
		t.Errorf("world cleared although big was refused: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(targets, "world", "a.txt")); !os.IsNotExist(err) {
		t.Errorf("world copied although big was refused: %v", err)
	}
}
