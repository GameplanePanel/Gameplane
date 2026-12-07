package files

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// deleteStatus sends DELETE /files/delete with query and returns the status.
func deleteStatus(t *testing.T, srvURL, query string) int {
	t.Helper()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodDelete, srvURL+"/files/delete?"+query, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("delete %s: %v", query, err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// type=file never removes a directory and type=dir never removes a file, so a
// client that checked the type earlier cannot remove an entry replaced since.
func TestDeleteType(t *testing.T) {
	srvURL, root := newServer(t)
	put(t, filepath.Join(root, "f"), "x")
	put(t, filepath.Join(root, "g"), "x")
	for _, d := range []string{"empty", "empty2"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}
	cases := []struct {
		query string
		want  int
		gone  string
		kept  string
	}{
		{"path=/empty&type=file", http.StatusConflict, "", "empty"},
		{"path=/f&type=dir", http.StatusConflict, "", "f"},
		{"path=/f&type=file", http.StatusNoContent, "f", ""},
		{"path=/empty&type=dir", http.StatusNoContent, "empty", ""},
		{"path=/g&type=link", http.StatusBadRequest, "", "g"},
		{"path=/empty2&type=dir&recursive=true", http.StatusBadRequest, "", "empty2"},
		{"path=/missing&type=file", http.StatusNotFound, "", ""},
	}
	for _, c := range cases {
		if got := deleteStatus(t, srvURL, c.query); got != c.want {
			t.Errorf("%s: status %d, want %d", c.query, got, c.want)
		}
		if c.gone != "" {
			if _, err := os.Lstat(filepath.Join(root, c.gone)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: %s still exists (%v)", c.query, c.gone, err)
			}
		}
		if c.kept != "" {
			if _, err := os.Lstat(filepath.Join(root, c.kept)); err != nil {
				t.Errorf("%s: %s was removed (%v)", c.query, c.kept, err)
			}
		}
	}
}

func TestRemoveOnly(t *testing.T) {
	dir := resolvedTempDir(t)
	put(t, filepath.Join(dir, "f"), "x")
	put(t, filepath.Join(dir, "full", "x"), "x")
	if err := os.Mkdir(filepath.Join(dir, "empty"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.Symlink("empty", filepath.Join(dir, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	fd, err := openat(unix.AT_FDCWD, dir, dirFlags, 0)
	if err != nil {
		t.Fatalf("open dir: %v", err)
	}
	defer closeFD(fd)
	if err := removeOnly(fd, "empty", removeFile); !errors.Is(err, errNotFile) {
		t.Fatalf("file-only on dir: got %v, want errNotFile", err)
	}
	if err := removeOnly(fd, "f", removeDir); !errors.Is(err, errNotDir) {
		t.Fatalf("dir-only on file: got %v, want errNotDir", err)
	}
	if err := removeOnly(fd, "full", removeDir); !errors.Is(err, unix.ENOTEMPTY) {
		t.Fatalf("dir-only on non-empty dir: got %v, want ENOTEMPTY", err)
	}
	if err := removeOnly(fd, "link", removeFile); err != nil {
		t.Fatalf("file-only on symlink to dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "empty")); err != nil {
		t.Fatalf("symlink target was removed: %v", err)
	}
	if err := removeOnly(fd, "f", removeAny); err != nil {
		t.Fatalf("any on file: %v", err)
	}
	if err := removeOnly(fd, "empty", removeAny); err != nil {
		t.Fatalf("any on empty dir: %v", err)
	}
	if !isDirAt(fd, "full") || isDirAt(fd, "missing") {
		t.Fatal("isDirAt: want true for a directory, false for a missing entry")
	}
}
