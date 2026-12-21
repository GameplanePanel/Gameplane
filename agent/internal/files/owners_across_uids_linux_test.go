package files

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const handOverChildEnv = "GAMEPLANE_HANDOVER_CHILD"

// TestHandOverInterruptedAcrossUIDs runs the owner hand-over the way a pod
// does: as the agent's own uid with only the CHOWN capability, so it cannot
// read a folder that is not its own. It moves a former game uid's 0700
// folder (taking it first to get in), leaves the game's own 0700 folder
// alone, and is cut short by a folder nobody can enter; the folder above it
// must stay the agent's so that a second walk, once the obstacle is gone, can
// still get in and finish. A third walk over the finished tree must succeed:
// the init container repeats it at every start. Last, a former-uid file that
// an older walk left inside a game folder is skipped while the game runs and
// moved by the walk before the game starts. Root only prepares the tree
// and launches the walks. CI runs this single compiled test under sudo;
// ordinary test runs skip it.
func TestHandOverInterruptedAcrossUIDs(t *testing.T) {
	if os.Getenv(handOverChildEnv) != "" {
		runHandOverChild(t)
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("root harness required to launch the agent uid with CHOWN")
	}
	const agent, game, former = 643143, 1000, 2000
	base, err := os.MkdirTemp("/tmp", "gameplane-handover-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	if err := os.Chmod(base, 0o755); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	childBinary := filepath.Join(base, "files.test")
	if err := os.WriteFile(childBinary, binary, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(childBinary, 0o755); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "data")
	// data/                  agent  0755 (the volume root, never handed over)
	// data/world/            agent  0700
	// data/world/level.dat   agent  0600
	// data/world/old/        former 0700 (the agent must take it to get in)
	// data/world/old/f       former 0600
	// data/world/stuck/      former 0000 (nobody gets in: the walk is cut short)
	// data/world/stuck/p     former 0600
	// data/world/private/    game   0700 (the game's own: left alone)
	// data/world/private/p   game   0600
	entries := []struct {
		rel  string
		dir  bool
		uid  int
		mode os.FileMode
	}{
		{"", true, agent, 0o755},
		{"world", true, agent, 0o700},
		{"world/level.dat", false, agent, 0o600},
		{"world/old", true, former, 0o700},
		{"world/old/f", false, former, 0o600},
		{"world/stuck", true, former, 0o700},
		{"world/stuck/p", false, former, 0o600},
		{"world/private", true, game, 0o700},
		{"world/private/p", false, game, 0o600},
	}
	for _, e := range entries {
		p := filepath.Join(root, e.rel)
		if e.dir {
			err = os.Mkdir(p, e.mode)
		} else {
			err = os.WriteFile(p, []byte("x"), e.mode)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// Owners and modes are set once every entry exists, deepest first.
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		p := filepath.Join(root, e.rel)
		if err := os.Chown(p, e.uid, e.uid); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, e.mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(root, "world/stuck"), 0); err != nil {
		t.Fatal(err)
	}
	walk := func(wantErr bool, beforeStart ...bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), childBinary, "-test.run=^TestHandOverInterruptedAcrossUIDs$", "-test.v")
		cmd.Env = append(os.Environ(), handOverChildEnv+"=1", "GAMEPLANE_HANDOVER_ROOT="+root,
			"GAMEPLANE_HANDOVER_UID="+strconv.Itoa(game), "GAMEPLANE_HANDOVER_FROM="+strconv.Itoa(former), "GAMEPLANE_HANDOVER_WANT_ERR="+strconv.FormatBool(wantErr),
			"GAMEPLANE_HANDOVER_BEFORE_START="+strconv.FormatBool(len(beforeStart) > 0 && beforeStart[0]))
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Credential:  &syscall.Credential{Uid: agent, Gid: agent, Groups: []uint32{}},
			AmbientCaps: []uintptr{unix.CAP_CHOWN},
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("hand-over walk as uid %d: %v\n%s", agent, err, out)
		}
	}
	owner := func(rel string) uint32 {
		t.Helper()
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(root, rel), &st); err != nil {
			t.Fatal(err)
		}
		return st.Uid
	}

	check := func(when string, want map[string]uint32) {
		t.Helper()
		for rel, uid := range want {
			if got := owner(rel); got != uid {
				t.Fatalf("after the %s walk %q is owned by %d, want %d", when, rel, got, uid)
			}
		}
	}

	// First walk: cut short by stuck, which the agent took but still cannot
	// enter. old moved; world stays the agent's so it can still get in.
	walk(true)
	check("cut-short", map[string]uint32{
		"": agent, "world": agent, "world/level.dat": game, "world/old": game, "world/old/f": game,
		"world/stuck": agent, "world/stuck/p": former, "world/private": game, "world/private/p": game,
	})

	// The obstacle goes away; the next start finishes the move, which needs
	// world to still let the agent in.
	if err := os.Chmod(filepath.Join(root, "world/stuck"), 0o700); err != nil {
		t.Fatal(err)
	}
	finished := map[string]uint32{
		"": agent, "world": game, "world/level.dat": game, "world/old": game, "world/old/f": game,
		"world/stuck": game, "world/stuck/p": game, "world/private": game, "world/private/p": game,
	}
	walk(false)
	check("second", finished)

	// A walk over the finished tree, whose 0700 folders the agent can no
	// longer enter, succeeds and changes nothing.
	walk(false)
	check("third", finished)

	// An older walk handed world/legacy over with a former-uid file inside.
	legacy := filepath.Join(root, "world/legacy")
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "f"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(filepath.Join(legacy, "f"), former, former); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(legacy, game, game); err != nil {
		t.Fatal(err)
	}
	finished["world/legacy"] = game
	finished["world/legacy/f"] = former
	// While the game runs the walk leaves the game's folders alone.
	walk(false)
	check("running-game", finished)
	// Before the game starts it looks inside them and gives them back.
	finished["world/legacy/f"] = game
	walk(false, true)
	check("before-start", finished)
}

// runHandOverChild is the walk itself, running as the agent uid.
func runHandOverChild(t *testing.T) {
	uid, err := strconv.Atoi(os.Getenv("GAMEPLANE_HANDOVER_UID"))
	if err != nil {
		t.Fatal(err)
	}
	wantErr := os.Getenv("GAMEPLANE_HANDOVER_WANT_ERR") == "true"
	from, err := strconv.Atoi(os.Getenv("GAMEPLANE_HANDOVER_FROM"))
	if err != nil {
		t.Fatal(err)
	}
	handOver := HandOver
	if os.Getenv("GAMEPLANE_HANDOVER_BEFORE_START") == "true" {
		handOver = HandOverBeforeStart
	}
	changed, err := handOver(os.Getenv("GAMEPLANE_HANDOVER_ROOT"), uid, uid, []int{from})
	t.Logf("uid %d changed %d entries, err %v", os.Getuid(), changed, err)
	if (err != nil) != wantErr {
		t.Fatalf("err = %v, want an error: %v", err, wantErr)
	}
}
