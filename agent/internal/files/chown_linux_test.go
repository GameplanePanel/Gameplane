package files

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func chownHandler(t *testing.T) (*handler, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "level.dat"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &handler{root: root}, root
}

func chownCall(t *testing.T, h *handler, query string) int {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/files/chown?"+query, nil)
	rr := httptest.NewRecorder()
	h.chownTarget(rr, req)
	return rr.Code
}

func TestWithChown(t *testing.T) {
	for _, uid := range []int{-1, 0} {
		h := &handler{}
		WithChown(uid, 1000)(h)
		if h.chown.enabled {
			t.Fatalf("WithChown(%d) enabled chown", uid)
		}
	}
	h := &handler{}
	WithChown(1000, 0)(h)
	if !h.chown.enabled || h.chown.uids[0] != 1000 || len(h.chown.gids) != 1 {
		t.Fatalf("WithChown(1000, 0): %+v (gid 0 must not be allowed)", h.chown)
	}
	WithChown(1000, 1000)(h)
	if len(h.chown.gids) != 2 || h.chown.gids[1] != 1000 {
		t.Fatalf("WithChown(1000, 1000): %+v", h.chown)
	}
}

func TestChownDisabled(t *testing.T) {
	h, _ := chownHandler(t)
	if code := chownCall(t, h, "path=/level.dat&uid=1000"); code != http.StatusNotImplemented {
		t.Fatalf("status %d, want 501", code)
	}
}

func TestChownRefusesOtherOwners(t *testing.T) {
	h, _ := chownHandler(t)
	WithChown(1000, 1000)(h)
	for _, q := range []string{"path=/level.dat&uid=0", "path=/level.dat&gid=0", "path=/level.dat&uid=4242"} {
		if code := chownCall(t, h, q); code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", q, code)
		}
	}
	for _, q := range []string{"path=/level.dat&uid=-1", "path=/level.dat&uid=abc", "path=/.gameplane-hidden&uid=1000", "path=/../x&uid=1000"} {
		if code := chownCall(t, h, q); code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, code)
		}
	}
	if code := chownCall(t, h, "path=/missing&uid="+strconv.Itoa(os.Getuid())); code != http.StatusNotFound {
		t.Errorf("missing path: status %d, want 404", code)
	}
}

func TestChownToOwnIDs(t *testing.T) {
	// Setting the caller's own ids needs no capability, so this runs
	// unprivileged and proves the call reaches the entry.
	h, root := chownHandler(t)
	WithChown(1000, 1000)(h)
	uid, gid := os.Getuid(), os.Getgid()
	if uid == 1000 || uid == 0 {
		t.Skip("needs a test user other than root and the game uid")
	}
	q := "path=/level.dat&uid=" + strconv.Itoa(uid) + "&gid=" + strconv.Itoa(gid)
	if code := chownCall(t, h, q); code != http.StatusNoContent {
		t.Fatalf("status %d, want 204", code)
	}
	if code := chownCall(t, h, "path=/level.dat"); code != http.StatusNoContent {
		t.Fatalf("no ids: status %d, want 204", code)
	}
	fi, err := os.Lstat(filepath.Join(root, "level.dat"))
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	if int(st.Uid) != uid || int(st.Gid) != gid {
		t.Fatalf("owner %d:%d, want %d:%d", st.Uid, st.Gid, uid, gid)
	}
	// Without CHOWN, a game uid other than ours is refused by the kernel.
	if code := chownCall(t, h, "path=/level.dat&uid=1000"); code != http.StatusForbidden {
		t.Fatalf("chown to game uid without capability: status %d, want 403", code)
	}
}

func TestStatReportsOwnerIDs(t *testing.T) {
	h, _ := chownHandler(t)
	e, err := h.statEntry([]string{"level.dat"})
	if err != nil {
		t.Fatal(err)
	}
	if int(e.UID) != os.Getuid() || int(e.GID) != os.Getgid() {
		t.Fatalf("entry owner %d:%d, want %d:%d", e.UID, e.GID, os.Getuid(), os.Getgid())
	}
	list, err := h.listDir(nil)
	if err != nil || len(list) != 1 || int(list[0].UID) != os.Getuid() {
		t.Fatalf("list owner: %+v, %v", list, err)
	}
}
