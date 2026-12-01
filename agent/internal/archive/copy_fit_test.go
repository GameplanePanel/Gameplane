package archive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// measureStaged counts each regular file's size in whole blocks and every other
// entry as one block. The fixture holds a.txt, sub, sub/b.txt and sub/link.
func TestMeasureStagedCountsBlocksAndEntries(t *testing.T) {
	root := stagedVolume(t, "world")
	src, err := os.OpenRoot(filepath.Join(root, "volumes", "world"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	blocks, entries, err := measureStaged(src, 4096)
	if err != nil {
		t.Fatal(err)
	}
	if blocks != 4 || entries != 4 {
		t.Fatalf("blocks=%d entries=%d, want 4 and 4", blocks, entries)
	}
}

// checkFit compares totals with the mount's total blocks and inodes, not free
// space, and skips the inode check on a mount that reports no inodes.
func TestCheckFitRefusesTreeThatExceedsMount(t *testing.T) {
	st := unix.Statfs_t{Bsize: 4096, Blocks: 3, Files: 3}
	if err := checkFit(3, 3, st); err != nil {
		t.Fatalf("tree that fits refused: %v", err)
	}
	if err := checkFit(4, 1, st); err == nil || !strings.Contains(err.Error(), "blocks") {
		t.Fatalf("error = %v, want a block refusal", err)
	}
	if err := checkFit(1, 4, st); err == nil || !strings.Contains(err.Error(), "inodes") {
		t.Fatalf("error = %v, want an inode refusal", err)
	}
	noInodes := st
	noInodes.Files = 0
	if err := checkFit(1, 1<<20, noInodes); err != nil {
		t.Fatalf("mount without inodes refused: %v", err)
	}
}

func TestPreflightVolumeAcceptsSmallTree(t *testing.T) {
	root := stagedVolume(t, "world")
	src, err := os.OpenRoot(filepath.Join(root, "volumes", "world"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	if err := preflightVolume(src, t.TempDir()); err != nil {
		t.Fatalf("small tree refused: %v", err)
	}
}

// A plain archive with world/up -> ".." must be refused in drop mode before the
// target is cleared: the link would sit at the mount root and climb out of it.
func TestCopyTopFolderContentsRefusesLinkClimbingOut(t *testing.T) {
	staging := stagedTopFolder(t)
	world := filepath.Join(staging, "unpacked", "volumes", "data", "world")
	if err := os.Symlink("..", filepath.Join(world, "up")); err != nil {
		t.Fatal(err)
	}
	targets, data := copyTargets(t)
	copied, err := copyTopFolderContents(filepath.Join(staging, "unpacked"), targets, "data", "world")
	if err == nil || !strings.Contains(err.Error(), `symlink "up"`) {
		t.Fatalf("error = %v, want a refusal naming the link", err)
	}
	if len(copied) != 0 {
		t.Errorf("copied = %v, want none", copied)
	}
	if _, err := os.Stat(filepath.Join(data, "old.txt")); err != nil {
		t.Errorf("target cleared despite refusal: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(data, "level.dat")); !os.IsNotExist(err) {
		t.Errorf("contents copied despite refusal: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(data, "up")); !os.IsNotExist(err) {
		t.Errorf("link created despite refusal: %v", err)
	}
}

// A link whose target stays inside the dropped folder still copies.
func TestCopyTopFolderContentsKeepsLinkInsideFolder(t *testing.T) {
	staging := stagedTopFolder(t)
	world := filepath.Join(staging, "unpacked", "volumes", "data", "world")
	if err := os.Symlink("../level.dat", filepath.Join(world, "region", "lvl")); err != nil {
		t.Fatal(err)
	}
	targets, data := copyTargets(t)
	copied, err := copyTopFolderContents(filepath.Join(staging, "unpacked"), targets, "data", "world")
	if err != nil || len(copied) != 1 {
		t.Fatalf("copied = %v, err = %v, want data copied", copied, err)
	}
	target, err := os.Readlink(filepath.Join(data, "region", "lvl"))
	if err != nil || target != "../level.dat" {
		t.Errorf("link = %q, %v, want ../level.dat", target, err)
	}
}
