package archive

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// checkUsable compares what the restored volumes need with the blocks and
// inodes the worker can use after clearing the targets, and skips the inode
// check on a filesystem that reports no inodes (F10).
func TestCheckUsableComparesWithFreePlusCleared(t *testing.T) {
	st := unix.Statfs_t{Bsize: 4096, Blocks: 100, Bavail: 2, Files: 100, Ffree: 2}
	fits := &filesystemUse{st: st, names: []string{"world"}, need: 3, entries: 3, freedBlocks: 1, freedIn: 1}
	if err := checkUsable(fits); err != nil {
		t.Fatalf("volumes that fit refused: %v", err)
	}
	tooBig := *fits
	tooBig.need = 4
	if err := checkUsable(&tooBig); err == nil || !strings.Contains(err.Error(), "blocks") || !strings.Contains(err.Error(), "world") {
		t.Fatalf("error = %v, want a block refusal naming world", err)
	}
	tooMany := *fits
	tooMany.entries = 4
	if err := checkUsable(&tooMany); err == nil || !strings.Contains(err.Error(), "inodes") {
		t.Fatalf("error = %v, want an inode refusal", err)
	}
	noInodes := tooMany
	noInodes.st.Files = 0
	if err := checkUsable(&noInodes); err != nil {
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
	blocks, inodes, err := measureTarget(root, 512)
	if err != nil {
		t.Fatal(err)
	}
	if inodes != 1 {
		t.Fatalf("inodes = %d, want 1 (a.bin and its hard link b.bin; lost+found left out)", inodes)
	}
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Join(dir, "a.bin"), &st); err != nil {
		t.Fatal(err)
	}
	// st_blocks is in 512-byte units, so a.bin alone, counted once, is st.Blocks.
	if want := uint64(st.Blocks); blocks != want {
		t.Fatalf("blocks = %d, want %d (a.bin once; b.bin and lost+found left out)", blocks, want)
	}
	if _, _, err := measureTarget(root, 0); err == nil {
		t.Fatal("zero block size accepted")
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
