package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const fallbackPayload = "private staged data"

func fallbackStat(t *testing.T, path string) unix.Stat_t {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func checkFallbackBytes(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Fatalf("read %s: got %q, want %q (err %v)", path, got, want, err)
	}
}

// Inject only the native rename failure. The actual directory descriptors,
// staged file, fallback publication and cleanup all use the test filesystem.
func tryCreateFallback(t *testing.T, ctx context.Context, implicit bool, failure error, before func(string, string)) (string, unix.Stat_t, error) {
	t.Helper()
	policy := effectPolicy("read", "unrelated")
	h := &handler{root: t.TempDir(), policy: &policy, ctx: ctx, operation: "write"}
	parent := fallbackStat(t, h.root)
	var staged unix.Stat_t
	called := false
	h.renameat2 = func(oldFD int, oldName string, newFD int, newName string, flags uint) error {
		if called || flags != unix.RENAME_NOREPLACE || newName != "new.txt" || filepath.Base(oldName) != oldName {
			t.Fatalf("unexpected renameat2(%q, %q, %d), repeated=%v", oldName, newName, flags, called)
		}
		called = true
		if !implicit && !strings.HasPrefix(oldName, ".create-") {
			t.Fatalf("expected an explicit create staging name, got %q", oldName)
		}
		for _, fd := range []int{oldFD, newFD} {
			var dir unix.Stat_t
			if err := unix.Fstat(fd, &dir); err != nil || dir.Dev != parent.Dev || dir.Ino != parent.Ino {
				t.Fatalf("rename descriptor %d is not pinned to the original parent: %v", fd, err)
			}
		}
		source := filepath.Join(h.root, oldName)
		staged = fallbackStat(t, source)
		if staged.Mode&unix.S_IFMT != unix.S_IFREG {
			t.Fatal("staged file is not regular")
		}
		if before != nil {
			before(source, filepath.Join(h.root, newName))
		}
		return failure
	}
	create := h.createFile
	if implicit {
		create = h.writeFile
	}
	err := create([]string{"new.txt"}, func(w io.Writer) error {
		_, err := io.WriteString(w, fallbackPayload)
		return err
	})
	if !called {
		t.Fatalf("native no-replace rename was never attempted: %v", err)
	}
	return h.root, staged, err
}

func checkFallbackEntryCount(t *testing.T, root string, want int) {
	t.Helper()
	if entries, err := os.ReadDir(root); err != nil || len(entries) != want {
		t.Fatalf("expected %d entries, got %v, err %v", want, entries, err)
	}
}

func TestCreateNoReplaceFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		implicit bool
	}{
		{"invalid flag", unix.EINVAL, false},
		{"unsupported operation", fmt.Errorf("renameat2: %w", unix.EOPNOTSUPP), false},
		{"missing syscall", unix.ENOSYS, false},
		{"implicit write", unix.EOPNOTSUPP, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, staged, err := tryCreateFallback(t, t.Context(), tc.implicit, tc.err, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkFallbackEntryCount(t, root, 1)
			path := filepath.Join(root, "new.txt")
			final := fallbackStat(t, path)
			if final.Dev != staged.Dev || final.Ino != staged.Ino || final.Nlink != 1 {
				t.Fatal("expected exactly one link to the staged inode")
			}
			checkFallbackBytes(t, path, fallbackPayload)
		})
	}
}

func TestCreateFallbackPreservesCompetitor(t *testing.T) {
	for _, kind := range []string{"regular", "directory", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			var competitor unix.Stat_t
			var data string
			root, _, err := tryCreateFallback(t, t.Context(), false, unix.EINVAL, func(_, dest string) {
				data = dest
				switch kind {
				case "directory":
					if err := os.Mkdir(dest, 0o700); err != nil {
						t.Fatal(err)
					}
					data = filepath.Join(dest, "member")
				case "symlink":
					data = filepath.Join(t.TempDir(), "victim")
					if err := os.Symlink(data, dest); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(data, []byte("winner"), 0o600); err != nil {
					t.Fatal(err)
				}
				competitor = fallbackStat(t, dest)
			})
			if !errors.Is(err, errFileExists) {
				t.Fatalf("got %v, want destination conflict", err)
			}
			dest := filepath.Join(root, "new.txt")
			if got := fallbackStat(t, dest); got.Dev != competitor.Dev || got.Ino != competitor.Ino || got.Mode != competitor.Mode {
				t.Fatal("competing entry was replaced")
			}
			checkFallbackEntryCount(t, root, 1)
			if kind == "symlink" {
				if link, err := os.Readlink(dest); err != nil || link != data {
					t.Fatalf("symlink now targets %q, err %v", link, err)
				}
			}
			checkFallbackBytes(t, data, "winner")
		})
	}
}

func TestCreateFallbackRejectsSubstitutedStage(t *testing.T) {
	var source, moved string
	var replacement unix.Stat_t
	root, staged, err := tryCreateFallback(t, t.Context(), false, unix.ENOSYS, func(temp, dest string) {
		source, moved = temp, filepath.Join(filepath.Dir(dest), "moved")
		if err := os.Rename(source, moved); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(source, []byte("substitute"), 0o600); err != nil {
			t.Fatal(err)
		}
		replacement = fallbackStat(t, source)
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("got %v, want permission denied", err)
	}
	checkFallbackEntryCount(t, root, 2)
	if _, err := os.Lstat(filepath.Join(root, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("destination should be absent, got %v", err)
	}
	for path, want := range map[string]unix.Stat_t{source: replacement, moved: staged} {
		if got := fallbackStat(t, path); got.Dev != want.Dev || got.Ino != want.Ino || got.Nlink != 1 {
			t.Fatalf("unexpected change to %s", path)
		}
	}
	checkFallbackBytes(t, moved, fallbackPayload)
	checkFallbackBytes(t, source, "substitute")
}

func TestCreateDoesNotFallbackOnIOError(t *testing.T) {
	root, _, err := tryCreateFallback(t, t.Context(), false, unix.EIO, nil)
	if !errors.Is(err, unix.EIO) {
		t.Fatalf("got %v, want I/O error", err)
	}
	checkFallbackEntryCount(t, root, 0)
}

func TestCreateFallbackHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	root, _, err := tryCreateFallback(t, ctx, false, unix.EOPNOTSUPP, func(_, _ string) { cancel() })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want cancellation", err)
	}
	checkFallbackEntryCount(t, root, 0)
}
