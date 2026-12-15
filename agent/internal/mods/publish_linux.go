//go:build linux

package mods

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

func publishMod(root *os.Root, src, dst string, swap bool) error {
	flags := uint(unix.RENAME_NOREPLACE)
	if swap {
		flags = unix.RENAME_EXCHANGE
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	fd := int(dir.Fd())
	return unix.Renameat2(fd, src, fd, dst, flags)
}
func (p modPublication) publishFiles(ctx context.Context, src string, info fs.FileInfo) error {
	old, err := p.root.Lstat(p.name)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if old != nil && old.Mode()&os.ModeSymlink != 0 {
		return ErrEscapesRoot
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.exclusive || old == nil {
		if p.previous != nil && p.previous.name == p.name {
			return errContentChanged
		}
		return publishMod(p.root, src, p.name, false)
	}
	if old.IsDir() != info.IsDir() || !old.IsDir() && !old.Mode().IsRegular() {
		return errors.New("incompatible content type")
	}
	if p.previous != nil && !os.SameFile(old, p.previous.info) {
		return errContentChanged
	}
	// A same-name update swaps the complete file or directory atomically.
	// It must never erase the old folder before the new one is in place.
	if err := publishMod(p.root, src, p.name, true); err != nil {
		return fmt.Errorf("swap content: %w", err)
	}
	if !sameEntry(p.root, src, old) || !sameEntry(p.root, p.name, info) {
		return p.undoSwap(src, info, errContentChanged)
	}
	if err := p.root.RemoveAll(src); err != nil {
		return p.undoSwap(src, info, err)
	}
	return nil
}

func (p modPublication) undoSwap(src string, info fs.FileInfo, cause error) error {
	if !sameEntry(p.root, p.name, info) {
		return cause
	}
	if err := publishMod(p.root, src, p.name, true); err != nil {
		return fmt.Errorf("restore previous content: %w", errors.Join(cause, err))
	}
	return cause
}
