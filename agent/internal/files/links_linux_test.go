package files

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// lkPost creates a link through the route ("symlink" or "link").
func lkPost(t *testing.T, srv, route, path, target string) int {
	t.Helper()
	code, _ := saDo(t, http.MethodPost, saURL(srv, "/files/"+route, "path", path, "target", target), nil)
	return code
}

func lkRead(t *testing.T, srv, path string) (int, string) {
	t.Helper()
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/read", "path", path), nil)
	return code, string(body)
}

func lkStat(t *testing.T, srv string, kv ...string) (int, Entry) {
	t.Helper()
	code, body := saDo(t, http.MethodGet, saURL(srv, "/files/stat", kv...), nil)
	var e Entry
	if code == http.StatusOK {
		if err := json.Unmarshal(body, &e); err != nil {
			t.Fatalf("decode stat %q: %v", body, err)
		}
	}
	return code, e
}

func TestSymlinkCreateRelativeThenRead(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"rel": "a.txt", "sub/up": "../a.txt", "dot": "./a.txt"} {
		if code := lkPost(t, srv, "symlink", "/"+name, target); code != http.StatusNoContent {
			t.Fatalf("symlink %s: status %d, want 204", name, code)
		}
		// The target is stored exactly as given.
		if got, err := os.Readlink(filepath.Join(root, name)); err != nil || got != target {
			t.Fatalf("stored target %q err=%v, want %q", got, err, target)
		}
		if code, body := lkRead(t, srv, "/"+name); code != http.StatusOK || body != "hello" {
			t.Fatalf("read through %s: %d %q, want 200 hello", name, code, body)
		}
	}
}

// Through the route a link must be relative and stay inside the data root
// read as a plain path: an absolute or climbing target is a 400 and nothing
// is created.
func TestSymlinkRouteRefusesAbsoluteAndClimbingTargets(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ path, target string }{
		{"/abs", "/a.txt"},
		{"/passwd-link", "/../../etc/passwd"},
		{"/sub/abs", "/a.txt"},
		{"/up", "../a.txt"},
		{"/up2", "a/../../a.txt"},
		{"/sub/up", "../../a.txt"},
		{"/deep", "../../../../../../etc/passwd"},
	} {
		code, body := saDo(t, http.MethodPost, saURL(srv, "/files/symlink", "path", c.path, "target", c.target), nil)
		if code != http.StatusBadRequest || !strings.HasPrefix(string(body), "path escapes root") {
			t.Errorf("symlink %s -> %s: %d %q, want 400 path escapes root", c.path, c.target, code, body)
		}
		if _, err := os.Lstat(filepath.Join(root, c.path)); !os.IsNotExist(err) {
			t.Errorf("link %s was created: %v", c.path, err)
		}
	}
}

// The depth counts from the link's real folder: a link made through a linked
// folder is judged from where it really lands.
func TestSymlinkDepthCountsFromRealParent(t *testing.T) {
	srv, root := saServer(t)
	if err := os.MkdirAll(filepath.Join(root, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	saWrite(t, filepath.Join(root, "x.txt"), []byte("x"), 0o644)
	// "ln" is one level deep as written but the folder a/b is two deep.
	if err := os.Symlink("a/b", filepath.Join(root, "ln")); err != nil {
		t.Fatal(err)
	}
	if code := lkPost(t, srv, "symlink", "/ln/l", "../../x.txt"); code != http.StatusNoContent {
		t.Fatalf("symlink ../../x.txt through a linked folder: status %d, want 204", code)
	}
	if got, err := os.Readlink(filepath.Join(root, "a", "b", "l")); err != nil || got != "../../x.txt" {
		t.Fatalf("stored link %q err=%v, want ../../x.txt in a/b", got, err)
	}
	if code, body := lkRead(t, srv, "/a/b/l"); code != http.StatusOK || body != "x" {
		t.Fatalf("read the new link: %d %q, want 200 x", code, body)
	}
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/symlink", "path", "/ln/m", "target", "../../../x.txt"), nil)
	if code != http.StatusBadRequest || !strings.HasPrefix(string(body), "path escapes root") {
		t.Fatalf("symlink ../../../x.txt: %d %q, want 400 path escapes root", code, body)
	}
	if _, err := os.Lstat(filepath.Join(root, "a", "b", "m")); !os.IsNotExist(err) {
		t.Fatalf("link a/b/m was created: %v", err)
	}
}

// A chain of links must not climb out: "a/up" -> ".." is fine at depth 1, but
// a second link whose target goes through it and then ".." is refused, because
// ".." may only lead a target.
func TestSymlinkChainCannotClimbOut(t *testing.T) {
	srv, root := saServer(t)
	if err := os.Mkdir(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := lkPost(t, srv, "symlink", "/a/up", ".."); code != http.StatusNoContent {
		t.Fatalf("symlink /a/up -> ..: status %d, want 204", code)
	}
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/symlink", "path", "/x", "target", "a/up/.."), nil)
	if code != http.StatusBadRequest || !strings.HasPrefix(string(body), "path escapes root") {
		t.Fatalf("symlink /x -> a/up/..: %d %q, want 400 path escapes root", code, body)
	}
	if _, err := os.Lstat(filepath.Join(root, "x")); !os.IsNotExist(err) {
		t.Fatalf("link /x was created: %v", err)
	}
}

func TestSymlinkRouteRefusesReservedTargetsAndNames(t *testing.T) {
	srv, root := saServer(t)
	for _, c := range []struct{ path, target string }{
		{"/m1", ".gameplane-mods.json"},
		{"/m2", "sub/.upload-1/x"},
		{"/m3", ".write-1"},
		{"/m4", "a/.dl-x"},
	} {
		code, body := saDo(t, http.MethodPost, saURL(srv, "/files/symlink", "path", c.path, "target", c.target), nil)
		if code != http.StatusBadRequest || string(body) != "dotfile access denied\n" {
			t.Errorf("symlink %s -> %s: %d %q, want 400 dotfile access denied", c.path, c.target, code, body)
		}
		if _, err := os.Lstat(filepath.Join(root, c.path)); !os.IsNotExist(err) {
			t.Errorf("link %s was created: %v", c.path, err)
		}
	}
	// A reserved link name is refused too.
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/symlink", "path", "/.gameplane-x", "target", "a"), nil)
	if code != http.StatusBadRequest || string(body) != "dotfile access denied\n" {
		t.Errorf("reserved link name: %d %q, want 400 dotfile access denied", code, body)
	}
	if _, err := os.Lstat(filepath.Join(root, ".gameplane-x")); !os.IsNotExist(err) {
		t.Errorf("reserved link was created: %v", err)
	}
}

func TestHardlinkRouteRefusesReservedTarget(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, ".gameplane-mods.json"), []byte("secret"), 0o600)
	code, body := saDo(t, http.MethodPost, saURL(srv, "/files/link", "path", "/x", "target", "/.gameplane-mods.json"), nil)
	if code != http.StatusBadRequest || string(body) != "dotfile access denied\n" {
		t.Fatalf("link to reserved file: %d %q, want 400 dotfile access denied", code, body)
	}
	if _, err := os.Lstat(filepath.Join(root, "x")); !os.IsNotExist(err) {
		t.Fatalf("link /x was created: %v", err)
	}
}

func TestTargetInRoot(t *testing.T) {
	for _, c := range []struct {
		depth  int
		target string
		want   error
	}{
		{0, "a", nil},
		{0, "./x", nil},
		{0, "", nil},
		{0, "a/", nil},
		{0, "a//b", nil},
		{0, ".env", nil},
		{0, ".gamepla", nil},
		{0, ".uploads", nil},
		// ".." may only lead the target: after a name it is refused at any depth.
		{1, "a/../../x", errPathOutOfRoot},
		{0, "a/../../x", errPathOutOfRoot},
		{1, "a/..", errPathOutOfRoot},
		{0, "a/..", errPathOutOfRoot},
		{3, "a/..", errPathOutOfRoot},
		{3, "a/b/../c", errPathOutOfRoot},
		{1, "../x", nil},
		{1, "../../x", errPathOutOfRoot},
		// "." is not a name, so a ".." after it still leads.
		{1, "./../x", nil},
		{1, "././..", nil},
		{0, "./../x", errPathOutOfRoot},
		{0, "../x", errPathOutOfRoot},
		{1, "../x", nil},
		{1, "../", nil},
		{1, "..", nil},
		{0, "..", errPathOutOfRoot},
		{1, "../../x", errPathOutOfRoot},
		{2, "../../x", nil},
		{2, "../../../x", errPathOutOfRoot},
		{0, "/a", errPathOutOfRoot},
		{3, "/", errPathOutOfRoot},
		{0, ".gameplane-x", errDotfile},
		{0, ".gameplane", errDotfile},
		{0, "a/.upload-1/b", errDotfile},
		{1, "../.write-1", errDotfile},
		{0, "../.gameplane-x", errPathOutOfRoot},
	} {
		err := targetInRoot(c.depth, c.target)
		if c.want == nil && err != nil || c.want != nil && !errors.Is(err, c.want) {
			t.Errorf("targetInRoot(%d, %q) = %v, want %v", c.depth, c.target, err, c.want)
		}
	}
}

// Links planted directly (the game can make them) resolve like a chroot when
// the agent follows them: an absolute or climbing target stays in the root.
func TestPlantedAbsoluteLinkResolvesInsideRoot(t *testing.T) {
	srv, root := saServer(t)
	if err := os.Symlink("/../../etc/passwd", filepath.Join(root, "passwd-link")); err != nil {
		t.Fatal(err)
	}
	host, hostErr := os.ReadFile("/etc/passwd")
	// No file at <root>/etc/passwd: the host file must not be reachable. The
	// walk refuses the dangling link: 400 with the path-escapes message.
	code, body := lkRead(t, srv, "/passwd-link")
	if code != http.StatusBadRequest || !strings.HasPrefix(body, "path escapes root") {
		t.Fatalf("read through escaping link: %d %q, want 400 path escapes root", code, body)
	}
	if hostErr == nil && len(host) > 0 && strings.Contains(body, string(host)) {
		t.Fatal("host /etc/passwd served through a link")
	}
	// With an in-root etc/passwd, the link resolves to that file like a chroot.
	if err := os.Mkdir(filepath.Join(root, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	saWrite(t, filepath.Join(root, "etc", "passwd"), []byte("in-root"), 0o644)
	if code, body := lkRead(t, srv, "/passwd-link"); code != http.StatusOK || body != "in-root" {
		t.Fatalf("read after creating in-root file: %d %q, want 200 in-root", code, body)
	}
}

func TestPlantedAbsoluteInRootLinkReads(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	if err := os.Symlink("/a.txt", filepath.Join(root, "abs")); err != nil {
		t.Fatal(err)
	}
	if code, body := lkRead(t, srv, "/abs"); code != http.StatusOK || body != "hello" {
		t.Fatalf("read through absolute link: %d %q, want 200 hello", code, body)
	}
}

func TestSymlinkOntoExistingNameIsConflict(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	if err := os.Symlink("a.txt", filepath.Join(root, "old-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/a.txt", "/old-link", "/dir"} {
		if code := lkPost(t, srv, "symlink", p, "other"); code != http.StatusConflict {
			t.Errorf("symlink onto %s: status %d, want 409", p, code)
		}
	}
	if got, err := os.Readlink(filepath.Join(root, "old-link")); err != nil || got != "a.txt" {
		t.Fatalf("existing link changed: %q %v", got, err)
	}
	if b, err := os.ReadFile(filepath.Join(root, "a.txt")); err != nil || string(b) != "a" {
		t.Fatalf("existing file changed: %q %v", b, err)
	}
}

func TestSymlinkRefusesBadTarget(t *testing.T) {
	srv, root := saServer(t)
	for _, target := range []string{"", strings.Repeat("a", maxLinkTarget+1)} {
		if code := lkPost(t, srv, "symlink", "/bad", target); code != http.StatusBadRequest {
			t.Errorf("target len %d: status %d, want 400", len(target), code)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "bad")); !os.IsNotExist(err) {
		t.Fatalf("link created for a bad target: %v", err)
	}
}

func TestHardlinkCreateSharesInode(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("data"), 0o644)
	if code := lkPost(t, srv, "link", "/h.txt", "/a.txt"); code != http.StatusNoContent {
		t.Fatalf("link: status %d, want 204", code)
	}
	ai, err := os.Lstat(filepath.Join(root, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	hi, err := os.Lstat(filepath.Join(root, "h.txt"))
	if err != nil {
		t.Fatal(err)
	}
	as, hs := ai.Sys().(*syscall.Stat_t), hi.Sys().(*syscall.Stat_t)
	if as.Ino != hs.Ino || as.Dev != hs.Dev || as.Nlink != 2 {
		t.Fatalf("inode %d/%d nlink %d, want one shared inode with 2 links", as.Ino, hs.Ino, as.Nlink)
	}
	if code, body := lkRead(t, srv, "/h.txt"); code != http.StatusOK || body != "data" {
		t.Fatalf("read hard link: %d %q", code, body)
	}
	// An existing destination is a conflict.
	if code := lkPost(t, srv, "link", "/h.txt", "/a.txt"); code != http.StatusConflict {
		t.Fatalf("link onto existing: status %d, want 409", code)
	}
}

func TestHardlinkToFolderIsConflict(t *testing.T) {
	srv, root := saServer(t)
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := lkPost(t, srv, "link", "/dir2", "/dir"); code != http.StatusConflict {
		t.Fatalf("link to folder: status %d, want 409", code)
	}
	if _, err := os.Lstat(filepath.Join(root, "dir2")); !os.IsNotExist(err) {
		t.Fatalf("folder link created: %v", err)
	}
}

// A link whose target is missing: stat?follow=true is 404 (stat(2) ENOENT),
// without follow the link itself is reported.
func TestStatDanglingLink(t *testing.T) {
	srv, root := saServer(t)
	if err := os.Symlink("nowhere", filepath.Join(root, "dang")); err != nil {
		t.Fatal(err)
	}
	if code, _ := lkStat(t, srv, "path", "/dang", "follow", "true"); code != http.StatusNotFound {
		t.Fatalf("follow stat of dangling link: status %d, want 404", code)
	}
	code, e := lkStat(t, srv, "path", "/dang")
	if code != http.StatusOK || e.Name != "dang" || e.Dir || !strings.HasPrefix(e.Mode, "L") {
		t.Fatalf("stat of dangling link: %d %+v, want 200 the link itself (mode L...)", code, e)
	}
}

func TestReadlinkReturnsTarget(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	for name, target := range map[string]string{"rel": "a.txt", "abs": "/a.txt", "dangling": "../nowhere"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		code, body := saDo(t, http.MethodGet, saURL(srv, "/files/readlink", "path", "/"+name), nil)
		var out struct {
			Target string `json:"target"`
		}
		if code != http.StatusOK || json.Unmarshal(body, &out) != nil || out.Target != target {
			t.Errorf("readlink %s: %d %q, want 200 target %q", name, code, body, target)
		}
	}
}

func TestReadlinkOnNonLinkIsConflict(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/a.txt", "/dir", "/"} {
		if code, _ := saDo(t, http.MethodGet, saURL(srv, "/files/readlink", "path", p), nil); code != http.StatusConflict {
			t.Errorf("readlink %s: status %d, want 409", p, code)
		}
	}
	if code, _ := saDo(t, http.MethodGet, saURL(srv, "/files/readlink", "path", "/missing"), nil); code != http.StatusNotFound {
		t.Errorf("readlink missing: status %d, want 404", code)
	}
}

func TestSymlinkToReservedNameIsRefusedOnRead(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, ".gameplane-mods.json"), []byte("secret"), 0o600)
	// Planted directly (the route refuses such a target): following the link
	// is refused, relative or absolute.
	for name, target := range map[string]string{"manifest": ".gameplane-mods.json", "manifest2": "/.gameplane-mods.json"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		code, body := lkRead(t, srv, "/"+name)
		if code != http.StatusBadRequest || body != "dotfile access denied\n" {
			t.Fatalf("read %s: %d %q, want 400 dotfile access denied", name, code, body)
		}
	}
}

func TestStatReportsLinkUnlessFollowed(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("hello"), 0o644)
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(root, "lnk")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("dir", filepath.Join(root, "dlnk")); err != nil {
		t.Fatal(err)
	}
	code, e := lkStat(t, srv, "path", "/lnk")
	if code != http.StatusOK || e.Name != "lnk" || e.Dir || !strings.HasPrefix(e.Mode, "L") {
		t.Fatalf("default stat: %d %+v, want the link itself (mode L...)", code, e)
	}
	code, e = lkStat(t, srv, "path", "/lnk", "follow", "true")
	if code != http.StatusOK || e.Dir || e.Size != 5 || strings.HasPrefix(e.Mode, "L") {
		t.Fatalf("follow stat: %d %+v, want the target file (size 5, not a link)", code, e)
	}
	code, e = lkStat(t, srv, "path", "/dlnk", "follow", "true")
	if code != http.StatusOK || !e.Dir || strings.HasPrefix(e.Mode, "L") {
		t.Fatalf("follow stat of folder link: %d %+v, want a folder", code, e)
	}
	code, e = lkStat(t, srv, "path", "/dlnk")
	if code != http.StatusOK || e.Dir || !strings.HasPrefix(e.Mode, "L") {
		t.Fatalf("default stat of folder link: %d %+v, want the link itself", code, e)
	}
}

func TestLinkRoutesRefuseDotDot(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ route, path, target string }{
		{"symlink", "/../x", "a.txt"},
		{"symlink", "/sub/../x", "a.txt"},
		{"link", "/../x", "/a.txt"},
		{"link", "/sub/../x", "/a.txt"},
		{"link", "/x", "/../a.txt"},
		{"link", "/x", "/sub/../a.txt"},
	} {
		if code := lkPost(t, srv, c.route, c.path, c.target); code != http.StatusBadRequest {
			t.Errorf("%s path=%s target=%s: status %d, want 400", c.route, c.path, c.target, code)
		}
	}
	if code, _ := saDo(t, http.MethodGet, saURL(srv, "/files/readlink", "path", "/sub/../x"), nil); code != http.StatusBadRequest {
		t.Errorf("readlink with ..: status %d, want 400", code)
	}
	if _, err := os.Lstat(filepath.Join(root, "x")); !os.IsNotExist(err) {
		t.Errorf("x was created: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(filepath.Dir(root), "x")); !os.IsNotExist(err) {
		t.Errorf("link created beside the root: %v", err)
	}
}

func TestDeleteLinkRemovesLinkOnly(t *testing.T) {
	srv, root := saServer(t)
	saWrite(t, filepath.Join(root, "a.txt"), []byte("keep"), 0o644)
	dir := filepath.Join(root, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saWrite(t, filepath.Join(dir, "f.txt"), []byte("inner"), 0o644)
	for name, target := range map[string]string{"lnk": "a.txt", "dlnk": "dir"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		for _, q := range [][]string{{"path", "/" + name}, {"path", "/" + name, "recursive", "true"}} {
			if _, err := os.Lstat(filepath.Join(root, name)); err != nil {
				if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
					t.Fatal(err)
				}
			}
			if code, _ := saDo(t, http.MethodDelete, saURL(srv, "/files/delete", q...), nil); code != http.StatusNoContent {
				t.Fatalf("delete %v: status %d, want 204", q, code)
			}
			if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
				t.Fatalf("link %s still present: %v", name, err)
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(root, "a.txt")); err != nil || string(b) != "keep" {
		t.Fatalf("link target file changed: %q %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "f.txt")); err != nil || string(b) != "inner" {
		t.Fatalf("link target folder contents changed: %q %v", b, err)
	}
}

func TestListThroughLinkToFolder(t *testing.T) {
	srv, root := saServer(t)
	dir := filepath.Join(root, "dir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	saWrite(t, filepath.Join(dir, "f.txt"), []byte("inner"), 0o644)
	for name, target := range map[string]string{"rel": "dir", "abs": "/dir"} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
		code, body := saDo(t, http.MethodGet, saURL(srv, "/files/list", "path", "/"+name), nil)
		var ents []Entry
		if code != http.StatusOK || json.Unmarshal(body, &ents) != nil || len(ents) != 1 || ents[0].Name != "f.txt" {
			t.Fatalf("list %s: %d %q, want 200 with f.txt", name, code, body)
		}
		// Intermediate links are followed for reads too.
		if code, body := lkRead(t, srv, "/"+name+"/f.txt"); code != http.StatusOK || body != "inner" {
			t.Fatalf("read through %s: %d %q", name, code, body)
		}
	}
}
