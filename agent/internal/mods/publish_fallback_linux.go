//go:build linux

package mods

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"strings"
	"syscall"

	"github.com/GameplanePanel/gameplane/agent/internal/filepublish"
	"golang.org/x/sys/unix"
)

// Revalidate after an unsupported rename. At this point a download or
// extraction may have taken minutes and a game can also write the volume.
func (p modPublication) publishReserved(ctx context.Context, src string, info fs.FileInfo, held string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	check := func() error {
		if !sameEntry(p.root, src, info) || !p.previous.matchesAt(p.root, held) {
			return errContentChanged
		}
		return ctx.Err()
	}
	return moveToReservation(p.root, src, p.name, info, check)
}

// Use the same operation for the rollback name. A volume that cannot hard
// link the existing file must refuse the update before displacing it.
func moveToReservation(root *os.Root, src, dest string, info fs.FileInfo, check func() error) error {
	if info.IsDir() {
		return moveDirectory(root, src, dest, info, check)
	}
	expected, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() {
		return errContentChanged
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	err = filepublish.Link(int(dir.Fd()), src, dest, func(st *unix.Stat_t) error {
		if st.Ino != expected.Ino || st.Dev != expected.Dev {
			return errContentChanged
		}
		return check()
	})
	if err == nil && !sameEntry(root, dest, info) {
		return errContentChanged
	}
	return err
}

// One leaf is a public mod name. Only the private extraction and rollback
// leaves created by the agent may start with a dot.
func validDirectoryMove(src, dest string) bool {
	public := dest
	token, staged := strings.CutPrefix(src, ".ex-")
	if staged {
		token = strings.TrimPrefix(token, "rollback-")
	} else {
		var held bool
		token, held = strings.CutPrefix(dest, ".ex-rollback-")
		if !held {
			return false
		}
		public = src
	}
	for _, component := range []string{public, token} {
		if component != strings.TrimSpace(component) || !fs.ValidPath(component) || validateComponent(component) != nil {
			return false
		}
	}
	return true
}

// A directory cannot be hard linked. An exclusive mkdir claims a new
// destination, and rename will refuse a populated directory or a symlink.
func moveDirectory(root *os.Root, src, dest string, info fs.FileInfo, check func() error) error {
	if !validDirectoryMove(src, dest) {
		return fs.ErrInvalid
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := root.Mkdir(dest, 0o700); err != nil {
		return err
	}
	slot, err := root.Lstat(dest)
	if err != nil || !slot.IsDir() {
		return errContentChanged
	}
	defer func() {
		// Never recurse into a directory a competing writer populated.
		if sameEntry(root, dest, slot) {
			_ = root.Remove(dest)
		}
	}()
	if err := check(); err != nil {
		return err
	}
	if !sameEntry(root, dest, slot) || !sameEntry(root, src, info) {
		return errContentChanged
	}
	// os.Root.Rename refuses an existing empty directory. Use renameat
	// within the same pinned directory to replace our verified empty slot.
	fd := int(dir.Fd())
	if err := unix.Renameat(fd, src, fd, dest); err != nil {
		if errors.Is(err, unix.ENOTEMPTY) {
			return fs.ErrExist
		}
		return err
	}
	if !sameEntry(root, dest, info) {
		return errContentChanged
	}
	return nil
}

// Without exchange the old entry must survive both a failed installation
// and a concurrent creator. Keep a private sibling during the short gap.
// Do not let cancellation interrupt recovery of the displaced entry.
func (p modPublication) replaceReserved(ctx context.Context, src string, info, old fs.FileInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	held := ".ex-rollback-" + rand.Text()
	err := moveToReservation(p.root, p.name, held, old, func() error {
		if !sameEntry(p.root, src, info) || !p.previous.matches(p.root) {
			return errContentChanged
		}
		return ctx.Err()
	})
	if err == nil {
		err = p.publishReserved(ctx, src, info, held)
	} else if !sameEntry(p.root, held, old) {
		// A network failure can leave the result of the move uncertain.
		// Never put a substitute into service or destroy the evidence.
		if !sameEntry(p.root, p.name, old) {
			slog.Error("mod displacement needs operator recovery", "entry", held, "err", err)
		}
		return err
	}
	return p.commitOrRestore(ctx, held, old, err)
}

func (p modPublication) commitOrRestore(ctx context.Context, held string, old fs.FileInfo, err error) error {
	if err != nil {
		if !old.IsDir() && sameEntry(p.root, p.name, old) {
			// The original link survived a cleanup failure.
			discardEntry(p.root, held, old)
			return err
		}
		restore := modPublication{root: p.root, name: p.name}
		if undo := restore.publishReserved(context.WithoutCancel(ctx), held, old, ""); undo != nil {
			slog.Error("mod rollback needs operator recovery", "entry", held, "err", undo)
			return fmt.Errorf("restore previous content: %w", errors.Join(errContentChanged, err, undo))
		}
		return err
	}
	// A cleanup failure must not put a partially removed tree back in service.
	discardEntry(p.root, held, old)
	return nil
}
