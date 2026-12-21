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
// enter a folder that is not its own. A first walk is cut short by a folder
// the agent cannot read; the folder above it must stay the agent's (mode
// 0700) so that a second walk, once the obstacle is gone, can still get in
// and finish. Root only prepares the tree and launches the walks. CI runs
// this single compiled test under sudo; ordinary test runs skip it.
func TestHandOverInterruptedAcrossUIDs(t *testing.T) {
	if os.Getenv(handOverChildEnv) != "" {
		runHandOverChild(t)
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("root harness required to launch the agent uid with CHOWN")
	}
	const agent, game = 643143, 1000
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
	// data/                  agent 0755 (the volume root, never handed over)
	// data/world/            agent 0700
	// data/world/level.dat   agent 0600
	// data/world/blocker/    game  0700 (the agent cannot enter it)
	// data/world/blocker/p   agent 0600
	entries := []struct {
		rel  string
		dir  bool
		uid  int
		mode os.FileMode
	}{
		{"", true, agent, 0o755},
		{"world", true, agent, 0o700},
		{"world/level.dat", false, agent, 0o600},
		{"world/blocker", true, game, 0o700},
		{"world/blocker/p", false, agent, 0o600},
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
	walk := func(wantErr bool) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), childBinary, "-test.run=^TestHandOverInterruptedAcrossUIDs$", "-test.v")
		cmd.Env = append(os.Environ(), handOverChildEnv+"=1", "GAMEPLANE_HANDOVER_ROOT="+root,
			"GAMEPLANE_HANDOVER_UID="+strconv.Itoa(game), "GAMEPLANE_HANDOVER_WANT_ERR="+strconv.FormatBool(wantErr))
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

	// First walk: cut short by blocker. level.dat moves, world stays the
	// agent's so the agent can still enter it, blocker/p is out of reach.
	walk(true)
	for rel, want := range map[string]uint32{"": agent, "world": agent, "world/level.dat": game, "world/blocker": game, "world/blocker/p": agent} {
		if got := owner(rel); got != want {
			t.Fatalf("after the cut-short walk %q is owned by %d, want %d", rel, got, want)
		}
	}

	// The obstacle goes away (the game opens its folder); the next start
	// finishes the move, which needs world to still let the agent in.
	if err := os.Chmod(filepath.Join(root, "world/blocker"), 0o755); err != nil {
		t.Fatal(err)
	}
	walk(false)
	for rel, want := range map[string]uint32{"": agent, "world": game, "world/level.dat": game, "world/blocker": game, "world/blocker/p": game} {
		if got := owner(rel); got != want {
			t.Fatalf("after the second walk %q is owned by %d, want %d", rel, got, want)
		}
	}
}

// runHandOverChild is the walk itself, running as the agent uid.
func runHandOverChild(t *testing.T) {
	uid, err := strconv.Atoi(os.Getenv("GAMEPLANE_HANDOVER_UID"))
	if err != nil {
		t.Fatal(err)
	}
	wantErr := os.Getenv("GAMEPLANE_HANDOVER_WANT_ERR") == "true"
	changed, err := HandOver(os.Getenv("GAMEPLANE_HANDOVER_ROOT"), uid, uid, nil)
	t.Logf("uid %d changed %d entries, err %v", os.Getuid(), changed, err)
	if (err != nil) != wantErr {
		t.Fatalf("err = %v, want an error: %v", err, wantErr)
	}
}
