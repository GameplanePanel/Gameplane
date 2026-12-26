package mods

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

type fallbackMod struct {
	modPublication
	src    string
	staged fs.FileInfo
}

func putFallbackContent(t *testing.T, root *os.Root, name, data string, folder bool) fs.FileInfo {
	t.Helper()
	path := name
	if folder {
		if err := root.Mkdir(name, 0o700); err != nil {
			t.Fatal(err)
		}
		path = filepath.Join(name, "child.jar")
	}
	if err := root.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := root.Lstat(name)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func checkFallbackContent(t *testing.T, root *os.Root, name, want string, info fs.FileInfo) {
	t.Helper()
	if got, err := root.Lstat(name); err != nil || !os.SameFile(got, info) {
		t.Fatalf("%s does not have the expected inode: %v", name, err)
	}
	if info.IsDir() {
		name = filepath.Join(name, "child.jar")
	}
	if data, err := root.ReadFile(name); err != nil || string(data) != want {
		t.Fatalf("read %s: got %q, want %q, err %v", name, data, want, err)
	}
}

func fallbackLedger(project string) string {
	return fmt.Sprintf(`{"version":1,"mods":{"pack":{"provider":"source","projectId":%q}}}`, project)
}

func newFallbackMod(t *testing.T, folder, update bool) *fallbackMod {
	t.Helper()
	root := secRoot(t)
	m := &fallbackMod{modPublication: modPublication{root: root, name: "pack", exclusive: !update}, src: ".dl-stage"}
	if folder {
		m.src = ".ex-stage"
	}
	m.staged = putFallbackContent(t, root, m.src, "new", folder)
	if update {
		old := putFallbackContent(t, root, m.name, "old", folder)
		m.previous = &installedContent{name: m.name, info: old, meta: ModMeta{Provider: "source", ProjectID: "p"}}
		putFallbackContent(t, root, manifestName, fallbackLedger("p"), false)
	}
	return m
}

func (m *fallbackMod) attempt(ctx context.Context, t *testing.T, failure error, race func()) error {
	t.Helper()
	want := uint(unix.RENAME_NOREPLACE)
	if m.previous != nil {
		want = unix.RENAME_EXCHANGE
	}
	calls := 0
	m.renameat2 = func(_ int, src string, _ int, dst string, flags uint) error {
		calls++
		if calls != 1 || src != m.src || dst != m.name || flags != want {
			t.Fatalf("unexpected renameat2 #%d: %s to %s, flags %d", calls, src, dst, flags)
		}
		if race != nil {
			race()
		}
		return failure
	}
	err := m.publish(ctx, m.src, m.staged)
	if calls != 1 {
		t.Fatalf("expected one native rename, got %d: %v", calls, err)
	}
	return err
}

func TestModPublishFallback(t *testing.T) {
	for _, tc := range []struct {
		name           string
		folder, update bool
		failure        error
	}{
		{"install file", false, false, unix.EINVAL},
		{"update file", false, true, fmt.Errorf("renameat2: %w", unix.EOPNOTSUPP)},
		{"install folder", true, false, unix.ENOSYS},
		{"update folder", true, true, unix.EOPNOTSUPP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newFallbackMod(t, tc.folder, tc.update)
			if err := m.attempt(t.Context(), t, tc.failure, nil); err != nil {
				t.Fatal(err)
			}
			checkFallbackContent(t, m.root, m.name, "new", m.staged)
			want := []string{m.name}
			if tc.update {
				want = append(want, manifestName)
			}
			entries, err := fs.ReadDir(m.root.FS(), ".")
			if err != nil || len(entries) != len(want) {
				t.Fatalf("expected only %v after publication, got %v, err %v", want, entries, err)
			}
			for _, entry := range entries {
				if !slices.Contains(want, entry.Name()) {
					t.Fatalf("publication left %q behind", entry.Name())
				}
			}
		})
	}
}

func TestModPublishFallbackPreservesCompetitor(t *testing.T) {
	for _, kind := range []string{"file", "folder", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			m := newFallbackMod(t, kind == "folder", false)
			var winner fs.FileInfo
			name := m.name
			err := m.attempt(t.Context(), t, unix.EINVAL, func() {
				if kind == "symlink" {
					name = "target"
					if err := m.root.Symlink(name, m.name); err != nil {
						t.Fatal(err)
					}
				}
				winner = putFallbackContent(t, m.root, name, "winner", kind == "folder")
			})
			if !errors.Is(err, os.ErrExist) {
				t.Fatalf("expected destination conflict, got %v", err)
			}
			if kind == "symlink" {
				if target, err := m.root.Readlink(m.name); err != nil || target != name {
					t.Fatalf("competing link now points to %q, err %v", target, err)
				}
			}
			checkFallbackContent(t, m.root, name, "winner", winner)
		})
	}
}

func TestModPublishFallbackStopsOnErrorOrCancellation(t *testing.T) {
	for _, update := range []bool{false, true} {
		for _, interrupted := range []bool{false, true} {
			t.Run(fmt.Sprintf("update=%t/cancel=%t", update, interrupted), func(t *testing.T) {
				m := newFallbackMod(t, true, update)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var err error
				var want error = unix.EIO
				if interrupted {
					want = context.Canceled
					err = m.attempt(ctx, t, unix.ENOSYS, cancel)
				} else {
					err = m.attempt(ctx, t, unix.EIO, nil)
				}
				if !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
				if update {
					checkFallbackContent(t, m.root, m.name, "old", m.previous.info)
				} else if _, err := m.root.Lstat(m.name); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("destination should be absent, got %v", err)
				}
			})
		}
	}
}

func TestModPublishFallbackRechecksProjectAndStage(t *testing.T) {
	for _, change := range []string{"ledger", "staged file"} {
		t.Run(change, func(t *testing.T) {
			m := newFallbackMod(t, false, true)
			var changed fs.FileInfo
			err := m.attempt(t.Context(), t, unix.EOPNOTSUPP, func() {
				if change == "ledger" {
					changed = putFallbackContent(t, m.root, manifestName, fallbackLedger("different"), false)
					return
				}
				if err := m.root.Rename(m.src, "moved"); err != nil {
					t.Fatal(err)
				}
				changed = putFallbackContent(t, m.root, m.src, "substitute", false)
			})
			if !errors.Is(err, errContentChanged) {
				t.Fatalf("expected content change, got %v", err)
			}
			checkFallbackContent(t, m.root, m.name, "old", m.previous.info)
			if change == "ledger" {
				checkFallbackContent(t, m.root, manifestName, fallbackLedger("different"), changed)
			} else {
				checkFallbackContent(t, m.root, "moved", "new", m.staged)
				checkFallbackContent(t, m.root, m.src, "substitute", changed)
			}
		})
	}
}

func TestMoveDirectoryRejectsInvalidLeaves(t *testing.T) {
	m := newFallbackMod(t, true, false)
	check := func(src, dest string) {
		t.Helper()
		err := moveDirectory(m.root, src, dest, m.staged, func() error { return nil })
		if !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("moveDirectory(%q, %q) returned %v, want fs.ErrInvalid", src, dest, err)
		}
		checkFallbackContent(t, m.root, m.src, "new", m.staged)
		if _, err := m.root.Lstat(m.name); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("unexpected reservation after invalid move: %v", err)
		}
	}
	for _, invalid := range []string{
		"", ".", "..", "../sibling", "parent/child", "parent/../pack",
		".hidden", ".ex-", ".ex-..", ".ex-../escape", ".ex-rollback-", ".ex-rollback-/child",
		".ex- bad", ".ex-dir\\file", ".ex-dir\x00", "pack\n",
	} {
		check(invalid, m.name)
		check(m.src, invalid)
		check(invalid, ".ex-rollback-held")
		check(m.name, invalid)
	}
	check(m.src, ".ex-rollback-held")
	check(m.name, ".ex-not-rollback")
	check(m.src, m.src)
	check(m.name, m.name)
}

func TestMoveToReservationPreservesCompetingChild(t *testing.T) {
	m := newFallbackMod(t, true, false)
	child := filepath.Join(m.name, "winner.jar")
	var winner fs.FileInfo
	err := moveToReservation(m.root, m.src, m.name, m.staged, func() error {
		winner = putFallbackContent(t, m.root, child, "winner", false)
		return nil
	})
	if err == nil {
		t.Fatal("published over a populated reservation")
	}
	checkFallbackContent(t, m.root, m.src, "new", m.staged)
	checkFallbackContent(t, m.root, child, "winner", winner)
}
