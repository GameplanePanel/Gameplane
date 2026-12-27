//go:build linux

package filepublish

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUnsupported(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{unix.EINVAL, true}, {unix.ENOSYS, true}, {unix.EOPNOTSUPP, true},
		{nil, false}, {unix.EIO, false}, {unix.EPERM, false}, {unix.EEXIST, false},
	} {
		err := tc.err
		if err != nil {
			err = fmt.Errorf("rename: %w", err)
		}
		if got := Unsupported(err); got != tc.want {
			t.Errorf("Unsupported(%v) = %v, want %v", err, got, tc.want)
		}
	}
}

func stageFile(t *testing.T) (string, int) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stage"), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	fd, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return dir, fd
}

func requireContents(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("read %s = %q, %v, want %q", path, got, err, want)
	}
}

func requireAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, got %v", path, err)
	}
}

func TestLinkPublishesPinnedFile(t *testing.T) {
	for _, name := range []string{"unchanged", "replaced"} {
		t.Run(name, func(t *testing.T) {
			dir, fd := stageFile(t)
			src, moved := filepath.Join(dir, "stage"), filepath.Join(dir, "moved")
			var before unix.Stat_t
			if err := unix.Lstat(src, &before); err != nil {
				t.Fatal(err)
			}
			err := Link(fd, "stage", "final", func(st *unix.Stat_t) error {
				if st.Dev != before.Dev || st.Ino != before.Ino {
					t.Fatal("check received the wrong file")
				}
				requireAbsent(t, filepath.Join(dir, "final"))
				if name == "replaced" {
					if err := os.Rename(src, moved); err != nil {
						t.Fatal(err)
					}
					return os.WriteFile(src, []byte("substitute"), 0o600)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			var published unix.Stat_t
			if err := unix.Lstat(filepath.Join(dir, "final"), &published); err != nil {
				t.Fatal(err)
			}
			if published.Dev != before.Dev || published.Ino != before.Ino {
				t.Fatal("destination does not link to the pinned file")
			}
			requireContents(t, filepath.Join(dir, "final"), "original")
			if name == "replaced" {
				requireContents(t, src, "substitute")
				requireContents(t, moved, "original")
			} else {
				requireAbsent(t, src)
			}
		})
	}
}

func TestLinkRejectsChangesDuringCheck(t *testing.T) {
	for _, change := range []string{"hardlink", "size"} {
		t.Run(change, func(t *testing.T) {
			dir, fd := stageFile(t)
			src, alias := filepath.Join(dir, "stage"), filepath.Join(dir, "alias")
			err := Link(fd, "stage", "final", func(*unix.Stat_t) error {
				if change == "hardlink" {
					return os.Link(src, alias)
				}
				return os.WriteFile(src, []byte("changed size"), 0o600)
			})
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("publication after %s change: %v", change, err)
			}
			requireAbsent(t, filepath.Join(dir, "final"))
			if change == "hardlink" {
				requireContents(t, src, "original")
				requireContents(t, alias, "original")
			} else {
				requireContents(t, src, "changed size")
			}
		})
	}
}

func TestLinkRejectsUnsafeNames(t *testing.T) {
	dir, fd := stageFile(t)
	check := func(*unix.Stat_t) error { return errors.New("unexpected caller check") }
	for _, name := range []string{"", ".", "..", "./stage", "sub/file", "../stage", filepath.Join(dir, "stage"), "a\x00b"} {
		if err := Link(fd, name, "final", check); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("source %q: %v", name, err)
		}
		if err := Link(fd, "stage", name, check); !errors.Is(err, os.ErrInvalid) {
			t.Errorf("destination %q: %v", name, err)
		}
	}
	if err := Link(fd, "stage", "stage", check); !errors.Is(err, os.ErrInvalid) {
		t.Errorf("same name: %v", err)
	}
	if err := Link(unix.AT_FDCWD, "stage", "final", check); !errors.Is(err, os.ErrInvalid) {
		t.Errorf("unbound directory: %v", err)
	}
	if err := Link(fd, "stage", "final", nil); !errors.Is(err, os.ErrInvalid) {
		t.Errorf("missing caller check: %v", err)
	}
	requireContents(t, filepath.Join(dir, "stage"), "original")
	requireAbsent(t, filepath.Join(dir, "final"))
}

func TestLinkRejectsUnsafeSources(t *testing.T) {
	dir, fd := stageFile(t)
	if err := os.Mkdir(filepath.Join(dir, "directory"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "target"), []byte("protected"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target", filepath.Join(dir, "symlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, "stage"), filepath.Join(dir, "hardlink")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"directory", "fifo", "symlink", "hardlink"} {
		err := Link(fd, name, "final", func(*unix.Stat_t) error { return errors.New("unexpected caller check") })
		if !errors.Is(err, os.ErrPermission) {
			t.Errorf("source %q: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("refused source %q no longer present: %v", name, err)
		}
		requireAbsent(t, filepath.Join(dir, "final"))
	}
	requireContents(t, filepath.Join(dir, "target"), "protected")
	requireContents(t, filepath.Join(dir, "stage"), "original")
}

func TestLinkPreservesEntriesOnRefusal(t *testing.T) {
	dir, fd := stageFile(t)
	denied := errors.New("caller refused")
	err := Link(fd, "stage", "final", func(*unix.Stat_t) error { return denied })
	if !errors.Is(err, denied) {
		t.Fatalf("caller refusal: %v", err)
	}
	requireAbsent(t, filepath.Join(dir, "final"))
	requireContents(t, filepath.Join(dir, "stage"), "original")

	if err := os.WriteFile(filepath.Join(dir, "existing"), []byte("protected"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("existing", filepath.Join(dir, "symlink")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"existing", "symlink"} {
		err := Link(fd, "stage", name, func(*unix.Stat_t) error { return nil })
		if !errors.Is(err, unix.EEXIST) {
			t.Errorf("destination %q: %v", name, err)
		}
		requireContents(t, filepath.Join(dir, name), "protected")
		requireContents(t, filepath.Join(dir, "stage"), "original")
	}
	if target, err := os.Readlink(filepath.Join(dir, "symlink")); err != nil || target != "existing" {
		t.Fatalf("destination symlink = %q, %v", target, err)
	}
}
