//go:build linux

package mods

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"

	"github.com/GameplanePanel/gameplane/agent/internal/filepublish"
	"golang.org/x/sys/unix"
)

var errRenameFlags = errors.New("content volume lacks rename flags")

func (p modPublication) renameEntry(src string, swap bool) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if swap {
		flags = unix.RENAME_EXCHANGE
	}
	dir, err := p.root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	fd := int(dir.Fd())
	rename := p.renameat2
	if rename == nil {
		rename = unix.Renameat2
	}
	err = rename(fd, src, fd, p.name, flags)
	if filepublish.Unsupported(err) {
		return fmt.Errorf("%w: %w", errRenameFlags, err)
	}
	return err
}

func (p modPublication) publishFiles(ctx context.Context, src string, info fs.FileInfo) error {
	old, err := p.root.Lstat(p.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if old != nil && old.Mode()&os.ModeSymlink != 0 {
		if p.exclusive {
			return fs.ErrExist
		}
		return ErrEscapesRoot
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.exclusive || old == nil {
		if p.previous != nil && p.previous.name == p.name {
			return errContentChanged
		}
		err := p.renameEntry(src, false)
		if errors.Is(err, errRenameFlags) {
			return p.publishReserved(ctx, src, info, "")
		}
		return err
	}
	if old.IsDir() != info.IsDir() || !old.IsDir() && !old.Mode().IsRegular() {
		return errors.New("incompatible content type")
	}
	if p.previous != nil && !os.SameFile(old, p.previous.info) {
		return errContentChanged
	}
	err = p.exchangeAndCleanup(src, info, old, p.root.RemoveAll)
	// Never retry a failed undo. A swap might already have taken effect.
	if errors.Is(err, errRenameFlags) && !errors.Is(err, errContentChanged) {
		return p.replaceReserved(ctx, src, info, old)
	}
	return err
}

func (p modPublication) exchangeAndCleanup(src string, info, old fs.FileInfo, remove func(string) error) error {
	// A same-name update swaps the complete file or directory atomically.
	// It must never erase the old folder before the new one is in place.
	if err := p.renameEntry(src, true); err != nil {
		return fmt.Errorf("swap content: %w", err)
	}
	if !sameEntry(p.root, src, old) || !sameEntry(p.root, p.name, info) {
		return p.undoSwap(src, info)
	}
	// This is the commit point. Cleanup can fail after deleting a subset of
	// the old tree. Restoring that subset would destroy the verified install.
	if err := remove(src); err != nil {
		slog.Warn("mod installed but previous content cleanup failed", "entry", src, "err", err)
	}
	return nil
}

func (p modPublication) undoSwap(src string, info fs.FileInfo) error {
	if !sameEntry(p.root, p.name, info) {
		return errContentChanged
	}
	if err := p.renameEntry(src, true); err != nil {
		return fmt.Errorf("restore previous content: %w", errors.Join(errContentChanged, err))
	}
	return errContentChanged
}
