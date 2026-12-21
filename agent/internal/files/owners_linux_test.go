package files

import (
	"os"
	"path/filepath"
	"testing"
)

// handOverTree makes a data folder with a file, a nested folder, a symbolic
// link and a reserved entry, all owned by the test's own user.
func handOverTree(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, d := range []string{"world/playerdata", ".gameplane-state"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"world/level.dat", "world/playerdata/p.dat", ".gameplane-state/x"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("level.dat", filepath.Join(root, "world/link")); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestHandOverChangesMatchingOwners(t *testing.T) {
	// Setting the caller's own ids needs no capability, so this runs
	// unprivileged and proves every matching entry is reached: world,
	// level.dat, link, playerdata and p.dat, but not the reserved folder.
	root := handOverTree(t)
	me, myGroup := os.Getuid(), os.Getgid()
	changed, err := handOverFrom(root, me, myGroup, []int{me}, []int{myGroup})
	if err != nil {
		t.Fatal(err)
	}
	if changed != 5 {
		t.Fatalf("changed %d entries, want 5", changed)
	}
	// Only the group matches: still changed.
	changed, err = handOverFrom(root, me, myGroup, nil, []int{myGroup})
	if err != nil || changed != 5 {
		t.Fatalf("group only: changed %d, err %v; want 5", changed, err)
	}
}

func TestHandOverSkipsOtherOwners(t *testing.T) {
	root := handOverTree(t)
	// The test user is neither an agent id nor a former game uid here, and
	// it is the target, so nothing matches.
	changed, err := HandOver(root, os.Getuid(), os.Getgid(), []int{4242})
	if err != nil || changed != 0 {
		t.Fatalf("changed %d, err %v; want 0, nil", changed, err)
	}
	if changed, err := HandOver(root, 0, 0, nil); err != nil || changed != 0 {
		t.Fatalf("root target: changed %d, err %v; want nothing done", changed, err)
	}
}

func TestHandOverErrors(t *testing.T) {
	if _, err := HandOver(filepath.Join(t.TempDir(), "missing"), 1000, 1000, nil); err == nil {
		t.Fatal("missing root: want an error")
	}
	if os.Getuid() == 0 {
		t.Skip("root reads any folder")
	}
	root := handOverTree(t)
	locked := filepath.Join(root, "world/playerdata")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	me := os.Getuid()
	changed, err := handOverFrom(root, me, -1, []int{me}, nil)
	if err == nil {
		t.Fatal("unreadable folder: want an error")
	}
	// The walk keeps going past the unreadable folder (level.dat and link
	// change), but playerdata and world, the folders above the failure,
	// keep their owner until a later walk can finish them (finding M-02).
	if changed != 2 {
		t.Fatalf("changed %d entries, want 2", changed)
	}
}
