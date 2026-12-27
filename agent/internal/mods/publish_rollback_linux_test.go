package mods

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUpdateCannotDisplaceAFileThatCannotBeLinkedBack(t *testing.T) {
	m := newFallbackMod(t, false, true)
	if err := m.root.Link(m.name, "other"); err != nil {
		t.Fatal(err)
	}
	err := m.attempt(t.Context(), t, unix.EINVAL, nil)
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("expected refusal before moving the installed name, got %v", err)
	}
	checkFallbackContent(t, m.root, m.name, "old", m.previous.info)
	checkFallbackContent(t, m.root, "other", "old", m.previous.info)
	checkFallbackContent(t, m.root, m.src, "new", m.staged)
	items, err := fs.ReadDir(m.root.FS(), ".")
	if err != nil || len(items) != 4 {
		t.Fatalf("unexpected rollback entries %v, %v", items, err)
	}
}

func TestUnsupportedExchangeRestoresOldFileAfterPublicationFailure(t *testing.T) {
	root := secRoot(t)
	if err := root.WriteFile("active.jar", []byte("in use"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(".dl-test", []byte("incoming"), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := root.Lstat("active.jar")
	if err != nil {
		t.Fatal(err)
	}
	next, err := root.Lstat(".dl-test")
	if err != nil {
		t.Fatal(err)
	}
	p := modPublication{root: root, name: "active.jar"}
	p.renameat2 = func(_ int, src string, _ int, _ string, flags uint) error {
		if flags != unix.RENAME_EXCHANGE {
			t.Fatal("expected a same-name update")
		}
		// The staged name still points to the same file, but it acquired
		// an unreviewed alias. Refuse the link and undo the displacement.
		if err := root.Link(src, "alias"); err != nil {
			t.Fatal(err)
		}
		return unix.EOPNOTSUPP
	}
	if err := p.publish(t.Context(), ".dl-test", next); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("linked staging file published: %v", err)
	}
	if !sameEntry(root, "active.jar", old) || !sameEntry(root, ".dl-test", next) || !sameEntry(root, "alias", next) {
		t.Fatal("lost the original or published the linked stage")
	}
	items, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(items) != 3 {
		t.Fatalf("failed rollback left entries %v, %v", items, err)
	}
}

func TestRollbackRespectsConcurrentCreatorsAfterCancellation(t *testing.T) {
	for _, winner := range []string{"", "player"} {
		t.Run("competitor_"+winner, func(t *testing.T) {
			root := secRoot(t)
			const held = ".ex-rollback-test"
			if err := root.Mkdir(held, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := root.WriteFile(held+"/config", []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			old, err := root.Lstat(held)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			p := modPublication{root: root, name: "pack"}
			if winner != "" {
				if err := root.WriteFile("pack", []byte(winner), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err = p.commitOrRestore(ctx, held, old, ctx.Err())
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
			saved := "pack"
			if winner != "" {
				saved = held
				data, readErr := root.ReadFile("pack")
				if readErr != nil || string(data) != winner || !errors.Is(err, errContentChanged) {
					t.Fatalf("concurrent creator lost: %q %v %v", data, readErr, err)
				}
			} else if _, err := root.Lstat(held); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("rollback entry remains: %v", err)
			}
			body, err := root.ReadFile(saved + "/config")
			if err != nil || !sameEntry(root, saved, old) || string(body) != "original" {
				t.Fatalf("lost previous folder: %s %v", body, err)
			}
		})
	}
}
