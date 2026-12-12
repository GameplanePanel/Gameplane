//go:build !linux

package mods

import (
	"errors"
	"os"
)

func publishMod(root *os.Root, src, dst string, exclusive []bool) error {
	if len(exclusive) > 0 && exclusive[0] {
		return errors.New("exclusive content publication unavailable on this platform")
	}
	return root.Rename(src, dst)
}
