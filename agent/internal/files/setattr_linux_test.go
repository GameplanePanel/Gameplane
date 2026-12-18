package files

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/go-chi/chi/v5"
	"golang.org/x/sys/unix"
)

// saServer mounts the files routes with opts on a fresh resolved root and
// serves them over httptest. It returns the server URL and the root.
func saServer(t *testing.T, opts ...Option) (string, string) {
	t.Helper()
	root := resolvedTempDir(t)
	r := chi.NewRouter()
	Mount(r, root, opts...)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv.URL, root
}

// saURL builds srv+route with the query given as key/value pairs.
func saURL(srv, route string, kv ...string) string {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Set(kv[i], kv[i+1])
	}
	return srv + route + "?" + q.Encode()
}

// saDo sends one request and returns its status and whole body.
func saDo(t *testing.T, method, target string, body io.Reader) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, body)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp.StatusCode, out
}

// saWrite creates a regular file with the given content and mode (the umask
// does not apply to the mode, so Chmod sets it exactly).
func saWrite(t *testing.T, p string, content []byte, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, content, perm); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	if err := os.Chmod(p, perm); err != nil {
		t.Fatalf("chmod %s: %v", p, err)
	}
}

func saPerm(t *testing.T, p string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	return fi.Mode().Perm()
}

func TestSetattrChmodFile(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("x"), 0o644)
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "mode", "640"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("status %d, want 204", code)
	}
	if got := saPerm(t, p); got != 0o640 {
		t.Fatalf("mode %o, want 640", got)
	}
}

func TestSetattrChmodFolderKeepsSetgid(t *testing.T) {
	srv, root := saServer(t)
	dir := filepath.Join(root, "world")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The setgid bit is set here directly: the route itself refuses it.
	if err := os.Chmod(dir, 0o755|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir); err != nil || fi.Mode()&os.ModeSetgid == 0 {
		t.Fatalf("setup: folder has no setgid bit (%v, %v)", fi, err)
	}
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/world", "mode", "750"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("status %d, want 204", code)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSetgid == 0 {
		t.Fatalf("folder lost its setgid bit: %v", fi.Mode())
	}
	if fi.Mode().Perm() != 0o750 {
		t.Fatalf("folder mode %o, want 750", fi.Mode().Perm())
	}
}

func TestSetattrRefusesBadMode(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("x"), 0o644)
	for _, mode := range []string{"01755", "4000", "9", "rw", "-1", "10000"} {
		code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "mode", mode), nil)
		if code != http.StatusBadRequest || strings.TrimSpace(string(body)) != "invalid attribute" {
			t.Errorf("mode %q: status %d body %q, want 400 invalid attribute", mode, code, body)
		}
	}
	if got := saPerm(t, p); got != 0o644 {
		t.Fatalf("refused modes changed the file to %o", got)
	}
}

func TestSetattrTimes(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("x"), 0o644)
	code, _ := saDo(t, http.MethodPost,
		saURL(srv, "/files/setattr", "path", "/level.dat", "atime", "1200000000", "mtime", "1210000000"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("set both: status %d, want 204", code)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	if st.Atim.Sec != 1200000000 || st.Mtim.Sec != 1210000000 {
		t.Fatalf("times atime=%d mtime=%d, want 1200000000 and 1210000000", st.Atim.Sec, st.Mtim.Sec)
	}
	// Only mtime given: atime is UTIME_OMIT and keeps its value.
	code, _ = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "mtime", "1220000000"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("mtime only: status %d, want 204", code)
	}
	fi, err = os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	st = fi.Sys().(*syscall.Stat_t)
	if st.Atim.Sec != 1200000000 || st.Mtim.Sec != 1220000000 {
		t.Fatalf("after mtime only: atime=%d mtime=%d, want atime kept at 1200000000 and mtime 1220000000", st.Atim.Sec, st.Mtim.Sec)
	}
	for _, q := range []string{"atime=-1", "mtime=abc"} {
		code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat")+"&"+q, nil)
		if code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", q, code)
		}
	}
}

func TestSetattrTruncate(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("hello world"), 0o644)
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "size", "5"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("shrink: status %d, want 204", code)
	}
	if got, _ := os.ReadFile(p); string(got) != "hello" {
		t.Fatalf("after shrink: %q, want %q", got, "hello")
	}
	code, _ = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "size", "10"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("grow: status %d, want 204", code)
	}
	want := []byte("hello\x00\x00\x00\x00\x00")
	if got, _ := os.ReadFile(p); !bytes.Equal(got, want) {
		t.Fatalf("after grow: %q, want %q", got, want)
	}
}

func TestSetattrTruncateFolderIsConflict(t *testing.T) {
	srv, root := saServer(t)
	if err := os.Mkdir(filepath.Join(root, "world"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/world", "size", "1"), nil)
	if code != http.StatusConflict || !strings.Contains(string(body), "is a directory") {
		t.Fatalf("status %d body %q, want 409 is a directory", code, body)
	}
}

func TestSetattrTruncateRootIsConflict(t *testing.T) {
	srv, _ := saServer(t)
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/", "size", "1"), nil)
	if code != http.StatusConflict || !strings.Contains(string(body), "is a directory") {
		t.Fatalf("status %d body %q, want 409 is a directory", code, body)
	}
}

func TestSetattrSizeOverLimit(t *testing.T) {
	srv, root := saServer(t, WithMaxUploadBytes(1024))
	p := filepath.Join(root, "level.dat")
	saWrite(t, p, []byte("x"), 0o644)
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "size", "1025"), nil)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("size 1025: status %d, want 413", code)
	}
	if fi, err := os.Stat(p); err != nil || fi.Size() != 1 {
		t.Fatalf("refused size changed the file: %v, %v", fi, err)
	}
	code, _ = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/level.dat", "size", "1024"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("size at the limit: status %d, want 204", code)
	}
}

func TestSetattrRefusesReservedName(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, ".gameplane-secret")
	saWrite(t, p, []byte("x"), 0o600)
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/.gameplane-secret", "mode", "644"), nil)
	if code != http.StatusBadRequest {
		t.Fatalf("reserved name: status %d, want 400", code)
	}
	if got := saPerm(t, p); got != 0o600 {
		t.Fatalf("reserved file mode changed to %o", got)
	}
}

func TestSetattrAllowsPlainDotfile(t *testing.T) {
	srv, root := saServer(t)
	p := filepath.Join(root, ".secret")
	saWrite(t, p, []byte("x"), 0o600)
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/.secret", "mode", "644"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("plain dotfile: status %d, want 204", code)
	}
	if got := saPerm(t, p); got != 0o644 {
		t.Fatalf("dotfile mode %o, want 644", got)
	}
}

// The data root is the game's own folder: a mode change on it is refused, also
// through a link that leads to it. Times on it are fine; a size stays a 409.
func TestSetattrRootModeIsForbidden(t *testing.T) {
	srv, root := saServer(t)
	before := saPerm(t, root)
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/", "mode", "700"), nil)
	if code != http.StatusForbidden {
		t.Fatalf("mode on /: status %d body %q, want 403", code, body)
	}
	if err := os.Symlink(".", filepath.Join(root, "r")); err != nil {
		t.Fatal(err)
	}
	code, body = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/r", "mode", "700"), nil)
	if code != http.StatusForbidden {
		t.Fatalf("mode through link to the root: status %d body %q, want 403", code, body)
	}
	if got := saPerm(t, root); got != before {
		t.Fatalf("root mode changed from %o to %o", before, got)
	}
	code, body = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/", "atime", "1200000000", "mtime", "1210000000"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("times on /: status %d body %q, want 204", code, body)
	}
	code, body = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/", "size", "1"), nil)
	if code != http.StatusConflict {
		t.Fatalf("size on /: status %d body %q, want 409", code, body)
	}
}

// setattr follows a link on its last component (resolved inside the root) and
// applies the change to the target, unless nofollow=true.
func TestSetattrFollowsSymlinksInsideRoot(t *testing.T) {
	srv, root := saServer(t)
	inside := filepath.Join(root, "target.txt")
	saWrite(t, inside, []byte("in"), 0o644)
	realDir := filepath.Join(root, "realdir")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(realDir, "x.txt")
	saWrite(t, deep, []byte("x"), 0o644)
	// An absolute target names a path inside the data root, like a chroot.
	for name, target := range map[string]string{"rel-link": "target.txt", "abs-link": "/target.txt", "linkdir": "realdir"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
	}
	for _, p := range []string{"/rel-link", "/abs-link"} {
		saWrite(t, inside, []byte("in"), 0o644)
		code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", p, "mode", "600"), nil)
		if code != http.StatusNoContent {
			t.Fatalf("%s: status %d body %q, want 204", p, code, body)
		}
		if got := saPerm(t, inside); got != 0o600 {
			t.Errorf("%s: link target mode %o, want 600", p, got)
		}
		if fi, err := os.Lstat(filepath.Join(root, strings.TrimPrefix(p, "/"))); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%s: link replaced: %v %v", p, fi, err)
		}
	}
	// A link in the middle of the path is always followed.
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/linkdir/x.txt", "mode", "600"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("/linkdir/x.txt: status %d body %q, want 204", code, body)
	}
	if got := saPerm(t, deep); got != 0o600 {
		t.Errorf("file reached through a linked folder mode %o, want 600", got)
	}
}

func TestSetattrNoFollowChangesLinkTimesOnly(t *testing.T) {
	srv, root := saServer(t)
	inside := filepath.Join(root, "target.txt")
	saWrite(t, inside, []byte("in"), 0o644)
	link := filepath.Join(root, "rel-link")
	if err := os.Symlink("target.txt", link); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(inside)
	if err != nil {
		t.Fatal(err)
	}
	const stamp = "1000000000"
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/rel-link", "mtime", stamp, "nofollow", "true"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("nofollow mtime: status %d body %q, want 204", code, body)
	}
	li, err := os.Lstat(link)
	if err != nil || li.ModTime().Unix() != 1000000000 {
		t.Fatalf("link's own mtime = %v err=%v, want 1000000000", li, err)
	}
	after, err := os.Stat(inside)
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("target mtime changed through nofollow: %v err=%v", after, err)
	}
	// Without nofollow the same request changes the target instead.
	code, body = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/rel-link", "mtime", "2000000000"), nil)
	if code != http.StatusNoContent {
		t.Fatalf("follow mtime: status %d body %q, want 204", code, body)
	}
	after, err = os.Stat(inside)
	if err != nil || after.ModTime().Unix() != 2000000000 {
		t.Fatalf("target mtime = %v err=%v, want 2000000000", after, err)
	}
	// A mode change never applies to a link itself: with nofollow=true it is
	// refused and the target keeps its mode.
	// The walk never opens a link: 400, the symbolic-link-in-path refusal.
	code, body = saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", "/rel-link", "mode", "600", "nofollow", "true"), nil)
	if code != http.StatusBadRequest || !strings.HasPrefix(string(body), "path escapes root") {
		t.Errorf("nofollow mode on a link: status %d body %q, want 400 path escapes root", code, body)
	}
	if got := saPerm(t, inside); got != 0o644 {
		t.Errorf("target mode changed to %o through nofollow", got)
	}
}

// A link can never reach outside the data root: an absolute target that names
// a host path resolves below the root, where it does not exist.
func TestSetattrSymlinksNeverEscapeRoot(t *testing.T) {
	srv, root := saServer(t)
	outside := resolvedTempDir(t)
	secret := filepath.Join(outside, "secret.txt")
	saWrite(t, secret, []byte("out"), 0o644)
	realDir := filepath.Join(outside, "realdir")
	if err := os.Mkdir(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	saWrite(t, filepath.Join(realDir, "x.txt"), []byte("x"), 0o644)
	links := map[string]string{
		"to-outside": secret,
		"linkdir":    realDir,
		"dotdot":     "../../../../../../" + strings.TrimPrefix(secret, "/"),
	}
	for name, target := range links {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatalf("symlink %s: %v", name, err)
		}
	}
	for _, p := range []string{"/to-outside", "/linkdir/x.txt", "/dotdot"} {
		// The target does not exist inside the root, so the link stays a
		// link and the descriptor walk refuses it.
		code, body := saDo(t, http.MethodPost, saURL(srv, "/files/setattr", "path", p, "mode", "600"), nil)
		if code != http.StatusBadRequest || !strings.HasPrefix(string(body), "path escapes root") {
			t.Errorf("%s: status %d body %q, want 400 path escapes root", p, code, body)
		}
	}
	if got := saPerm(t, secret); got != 0o644 {
		t.Errorf("file outside root changed to %o", got)
	}
	if got := saPerm(t, filepath.Join(realDir, "x.txt")); got != 0o644 {
		t.Errorf("file reached through a linked folder changed to %o", got)
	}
}

func TestStatfsReportsVolume(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "level.dat"), []byte("x"), 0o644)
	for _, p := range []string{"/", "/level.dat"} {
		code, body := saDo(t, http.MethodGet, saURL(srv, "/files/statfs", "path", p), nil)
		if code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", p, code)
		}
		var s Statfs
		if err := json.Unmarshal(body, &s); err != nil {
			t.Fatalf("%s: decode %q: %v", p, body, err)
		}
		if s.BlockSize == 0 || s.FragSize == 0 || s.Blocks == 0 || s.NameMax == 0 {
			t.Fatalf("%s: implausible figures %+v", p, s)
		}
		if s.BlocksAvail > s.BlocksFree {
			t.Fatalf("%s: available %d exceeds free %d", p, s.BlocksAvail, s.BlocksFree)
		}
	}
}

func TestStatfsMissingPathIs404(t *testing.T) {
	srv, _ := saServer(t)
	code, _ := saDo(t, http.MethodGet, saURL(srv, "/files/statfs", "path", "/missing"), nil)
	if code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", code)
	}
}

func TestStatfsFromFallsBackToBlockSize(t *testing.T) {
	// A zero or negative fragment size falls back to the block size.
	s := statfsFrom(&unix.Statfs_t{
		Bsize:   4096,
		Frsize:  -1,
		Namelen: 255,
		Flags:   unix.ST_RDONLY,
		Fsid:    unix.Fsid{Val: [2]int32{1, 2}},
	})
	if s.FragSize != 4096 || s.BlockSize != 4096 || s.NameMax != 255 || !s.ReadOnly {
		t.Fatalf("statfsFrom: %+v", s)
	}
	if want := uint64(1)<<32 | 2; s.ID != want {
		t.Fatalf("id %#x, want %#x", s.ID, want)
	}
}
