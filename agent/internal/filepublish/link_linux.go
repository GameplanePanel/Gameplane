//go:build linux

// Package filepublish publishes staged files without replacing existing entries
// on Linux filesystems that lack renameat2 no-replace support.
package filepublish

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Unsupported reports whether a no-replace rename can fall back to Link.
func Unsupported(err error) bool {
	return errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOSYS)
}

func basename(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00")
}

// Link publishes a single-link regular file within dir. The caller verifies
// the pinned file and its authority in check before the destination is created.
func Link(dir int, src, dst string, check func(*unix.Stat_t) error) error {
	if dir < 0 || !basename(src) || !basename(dst) || src == dst || check == nil {
		return os.ErrInvalid
	}
	fd, err := unix.Openat(dir, src, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open staged file: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("inspect staged file: %w", err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
		return os.ErrPermission
	}
	staged := st
	if err := check(&st); err != nil {
		return err
	}

	// A rename can change ctime without changing the pinned file's contents.
	var current unix.Stat_t
	if err := unix.Fstat(fd, &current); err != nil {
		return fmt.Errorf("recheck staged file: %w", err)
	}
	if current.Nlink != 1 || current.Size != staged.Size || current.Mode != staged.Mode ||
		current.Uid != staged.Uid || current.Gid != staged.Gid || current.Mtim != staged.Mtim {
		return os.ErrPermission
	}

	// Follow only our own descriptor. A replacement at src cannot become dst.
	if err := unix.Linkat(unix.AT_FDCWD, "/proc/self/fd/"+strconv.Itoa(fd), dir, dst, unix.AT_SYMLINK_FOLLOW); err != nil {
		return fmt.Errorf("publish staged file: %w", err)
	}
	// The exclusive link committed the write. Cleanup is best effort.
	Discard(dir, src, &staged)
	return nil
}

// Discard removes the staging name only if it still identifies the pinned file.
func Discard(dir int, src string, staged *unix.Stat_t) {
	if dir < 0 || !basename(src) || staged == nil {
		return
	}
	var current unix.Stat_t
	if err := unix.Fstatat(dir, src, &current, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if !errors.Is(err, unix.ENOENT) {
			slog.Warn("could not inspect staged file during cleanup", "error", err)
		}
		return
	}
	if current.Mode&unix.S_IFMT != unix.S_IFREG || current.Dev != staged.Dev || current.Ino != staged.Ino {
		return
	}
	if err := unix.Unlinkat(dir, src, 0); err != nil && !errors.Is(err, unix.ENOENT) {
		slog.Warn("could not remove staged file", "error", err)
	}
}
