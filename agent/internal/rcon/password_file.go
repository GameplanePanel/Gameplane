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

const projectedPasswordPath = "/etc/gameplane/rcon/password"

// PasswordFromFile reopens the configured credential on each authentication.
// Game-managed paths resolve beneath the data mount. The operator supplies a
// path on a separate read-only volume when it projects a Kubernetes Secret.
func PasswordFromFile(dataRoot, path string, nestedProjection bool) PassFn {
	return func() (string, error) {
		f, err := openPasswordFile(dataRoot, path, nestedProjection)
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		return readPasswordFile(f)
	}
}

func openPasswordFile(dataRoot, path string, nestedProjection bool) (*os.File, error) {
	if nestedProjection {
		if path != projectedPasswordPath {
			return nil, errors.New("invalid projected RCON password path")
		}
		// The Secret mount's ancestors can be on the writable game volume.
		// Refuse symlinks on the way to the mount descriptor.
		return openVolumePassword(filepath.Dir(path), "password", unix.RESOLVE_NO_SYMLINKS)
	}
	if path == "" || filepath.Clean(path) == "." {
		return nil, errors.New("no rcon password file configured")
	}
	root, err := filepath.Abs(dataRoot)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if abs == root {
		return nil, errors.New("rcon password file must be below the data root")
	}
	if relative, inside := strings.CutPrefix(abs, strings.TrimSuffix(root, "/")+"/"); inside {
		return openVolumePassword(root, relative, 0)
	}
	// A separately configured credential outside the game volume can follow
	// kubelet's projected key on each rotation.
	return os.OpenFile(filepath.Clean(abs), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
}

func openVolumePassword(root, relative string, resolveRoot uint64) (*os.File, error) {
	dir, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: resolveRoot,
	})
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
