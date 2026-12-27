//go:build !linux

package mods

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

func (p modPublication) publishFiles(ctx context.Context, src string, info fs.FileInfo) error {
	if p.exclusive || p.previous != nil {
		return errors.New("atomic scoped content publication unavailable on this platform")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if old, err := p.root.Lstat(p.name); err == nil {
		if old.Mode()&os.ModeSymlink != 0 || info.IsDir() != old.IsDir() {
			return ErrEscapesRoot
		}
		if info.IsDir() {
			if err := p.root.RemoveAll(p.name); err != nil {
				return err
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return p.root.Rename(src, p.name)
}
