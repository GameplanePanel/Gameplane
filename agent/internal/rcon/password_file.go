package rcon

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Kubernetes permits at most 1 MiB of data in a Secret.
const maxPasswordFileBytes = 1 << 20

// PasswordFromFile reopens the configured credential on each authentication.
// Game-managed paths resolve beneath the data mount. The operator supplies a
// path on a separate read-only volume when it projects a Kubernetes Secret.
func PasswordFromFile(dataRoot, path string) PassFn {
	return func() (string, error) {
		if path == "" || filepath.Clean(path) == "." {
			return "", errors.New("no rcon password file configured")
		}
		root, err := filepath.Abs(dataRoot)
		if err != nil {
			return "", err
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return "", err
		}
		relative, err := filepath.Rel(root, abs)
		if err != nil {
			return "", err
		}
		var f *os.File
		if filepath.IsLocal(relative) {
			f, err = openGamePassword(root, relative)
		} else {
			// This path comes from the agent configuration and is outside
			// the writable game volume. Follow the projected key on rotation.
			f, err = os.OpenFile(abs, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
		}
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		return readPasswordFile(f)
	}
}

func openGamePassword(root, relative string) (*os.File, error) {
	dir, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(dir) }()
	// A single kernel lookup confines relative symlinks across renames
	// and excludes other volumes mounted below the game data directory.
	fd, err := unix.Openat2(dir, relative, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NONBLOCK | unix.O_NOCTTY,
		Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV,
	})
	if err != nil {
		return nil, err
	}
	if fd < 0 {
		return nil, unix.EBADF
	}
	return os.NewFile(uintptr(fd), relative), nil
}

func readPasswordFile(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("rcon password file must be regular")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxPasswordFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(b) > maxPasswordFileBytes {
		return "", errors.New("rcon password file exceeds 1 MiB")
	}
	return strings.TrimSpace(string(b)), nil
}
