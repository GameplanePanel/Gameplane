package files

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const sharedGroupTestEnv = "GAMEPLANE_FILE_SHARED_GROUP_TEST"

func TestSharedGroupOf(t *testing.T) {
	for _, tc := range []struct {
		name    string
		primary int
		groups  []int
		want    int
	}{
		{"no groups", 65532, nil, -1},
		{"only primary", 65532, []int{65532}, -1},
		{"fsGroup", 65532, []int{1000}, 1000},
		{"fsGroup and primary", 65532, []int{65532, 1000}, 1000},
		{"fsGroup listed twice", 65532, []int{1000, 1000}, 1000},
		{"two groups", 65532, []int{1000, 2000}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sharedGroupOf(tc.primary, tc.groups); got != tc.want {
				t.Fatalf("sharedGroupOf(%d, %v) = %d, want %d", tc.primary, tc.groups, got, tc.want)
			}
		})
	}
}

func TestWithSharedGroup(t *testing.T) {
	h := &handler{}
	WithSharedGroup(-1)(h)
	if h.hasSharedGroup {
		t.Fatal("a negative group must leave new entries unshared")
	}
	WithSharedGroup(1000)(h)
	if !h.hasSharedGroup || h.sharedGroup != 1000 {
		t.Fatalf("WithSharedGroup(1000): %+v", h)
	}
}

// TestNewEntriesSharedAcrossUIDs proves that files and folders the agent
// (UID 65532) creates can be changed by the game (UID 1000) when both are in
// the pod's filesystem group, and that the agent never needs a capability for
// it. Like TestFileAccessAcrossUIDs it needs root only to launch the children;
// CI runs it in the same sudo step.
func TestNewEntriesSharedAcrossUIDs(t *testing.T) {
	if role := os.Getenv(sharedGroupTestEnv); role != "" {
		runSharedGroupChild(t, role)
		return
	}
	if os.Geteuid() != 0 {
		t.Skip("root harness required to launch distinct unprivileged UIDs")
	}
	base, err := os.MkdirTemp("/tmp", "gameplane-shared-group-")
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
	const sharedGroup = 5000
	root := filepath.Join(base, "data")
	if err := os.Mkdir(root, 0o775); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(root, 0, sharedGroup); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o775); err != nil {
		t.Fatal(err)
	}
	run := func(role string, uid uint32) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), childBinary, "-test.run=^TestNewEntriesSharedAcrossUIDs$", "-test.v")
		cmd.Env = append(os.Environ(), sharedGroupTestEnv+"="+role, "GAMEPLANE_FILE_ROOT="+root)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid, Groups: []uint32{sharedGroup}}}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s UID %d: %v\n%s", role, uid, err, out)
		}
	}
	run("agent", 65532)
	for _, tc := range []struct {
		rel  string
		mode uint32
	}{
		{"world", 0o775},
		{"world/region", 0o775},
		{"world/level.dat", 0o664},
	} {
		var st unix.Stat_t
		if err := unix.Lstat(filepath.Join(root, tc.rel), &st); err != nil {
			t.Fatal(err)
		}
		if st.Uid != 65532 || st.Gid != sharedGroup || st.Mode&0o7777 != tc.mode {
			t.Fatalf("%s: uid %d gid %d mode %o, want 65532 %d %o", tc.rel, st.Uid, st.Gid, st.Mode&0o7777, sharedGroup, tc.mode)
		}
	}
	run("game", 1000)
}

func runSharedGroupChild(t *testing.T, role string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("file operations must run unprivileged")
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil || !strings.Contains(string(status), "CapEff:\t0000000000000000\n") {
		t.Fatalf("child has effective capabilities or cannot inspect them: %v", err)
	}
	root := os.Getenv("GAMEPLANE_FILE_ROOT")
	if role == "agent" {
		h := &handler{root: root}
		WithSharedGroup(DetectSharedGroup())(h)
		if !h.hasSharedGroup || h.sharedGroup != 5000 {
			t.Fatalf("agent did not detect the shared group: %+v", h)
		}
		if err := h.makeDirs([]string{"world", "region"}); err != nil {
			t.Fatal(err)
		}
		if err := h.writeFile([]string{"world", "level.dat"}, func(w io.Writer) error {
			_, err := io.WriteString(w, "uploaded")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	// The game changes the uploaded file, adds and renames inside the
	// uploaded folders, and deletes what the agent made.
	f, err := os.OpenFile(filepath.Join(root, "world", "level.dat"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatalf("game cannot write the uploaded file: %v", err)
	}
	if _, err := io.WriteString(f, "\nsaved by game"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	region := filepath.Join(root, "world", "region")
	if err := os.WriteFile(filepath.Join(region, "r.0.0.mca.tmp"), []byte("chunk"), 0o644); err != nil {
		t.Fatalf("game cannot create in the uploaded folder: %v", err)
	}
	if err := os.Rename(filepath.Join(region, "r.0.0.mca.tmp"), filepath.Join(region, "r.0.0.mca")); err != nil {
		t.Fatalf("game cannot rename in the uploaded folder: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "world", "level.dat")); err != nil {
		t.Fatalf("game cannot delete the uploaded file: %v", err)
	}
	if err := os.RemoveAll(region); err != nil {
		t.Fatalf("game cannot delete the uploaded folder: %v", err)
	}
}
