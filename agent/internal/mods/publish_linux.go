//go:build linux

package mods

import (
	"os"

	"golang.org/x/sys/unix"
)

func publishMod(root *os.Root, src, dst string, exclusive []bool) error {
	if len(exclusive) == 0 || !exclusive[0] {
		return root.Rename(src, dst)
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	fd := int(dir.Fd())
	return unix.Renameat2(fd, src, fd, dst, unix.RENAME_NOREPLACE)
}
