package files

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"golang.org/x/sys/unix"
)

// Symbolic links are followed the way a chroot follows them: every link is
// resolved inside the data root (openat2 with RESOLVE_IN_ROOT), so an
// absolute target or ".." can never leave it. Resolution turns a path into
// its resolved components below the root; the operation itself then runs on
// those components through the usual O_NOFOLLOW descriptor walk, so a link
// swapped in after the resolution is refused rather than followed.
//
// Intermediate components are always followed. The last one is followed only
// by operations that act on a link's target (open, list, write, setattr,
// stat with follow=true), never by those that act on the link itself
// (delete, rename, lstat, readlink).

// reservedPrefixes name the entries the agent and the operator keep for
// themselves: Gameplane's own state and the temporary files of writes in
// progress. They are never listed, read, written or followed into.
var reservedPrefixes = []string{
	".gameplane",
	".write-", ".create-", ".upload-", ".stream-", ".edit-",
	".archive-", ".manifest-", ".ex-", ".up-", ".dl-",
}

// reservedName reports whether the single path component name is reserved.
func reservedName(name string) bool {
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// hasReservedComponent reports whether any component of the slash-separated
// relative path rel is reserved.
func hasReservedComponent(rel string) bool {
	for c := range strings.SplitSeq(rel, "/") {
		if reservedName(c) {
			return true
		}
	}
	return false
}

// errNoOpenat2 marks a kernel without openat2 (before Linux 5.6). Paths are
// then used as written, and the walk refuses any link as before.
var errNoOpenat2 = errors.New("openat2 not available")

// followComponents resolves the symbolic links of comps inside the root and
// returns the resolved components. With final unset the last component is kept
// as written (the operation acts on that entry itself). A missing last
// component is kept too, so a new file can be created through a linked
// folder. On a kernel without openat2 comps is returned unchanged.
func (h *handler) followComponents(comps []string, final bool) ([]string, error) {
	if len(comps) == 0 || h.policy != nil && !h.followLinks {
		return comps, nil
	}
	parents, name := parentsOf(comps), comps[len(comps)-1]
	if final {
		resolved, err := h.realPath(comps)
		switch {
		case err == nil:
			return resolved, nil
		case errors.Is(err, errNoOpenat2):
			return comps, nil
		case !errors.Is(err, unix.ENOENT):
			return nil, err
		}
	}
	// Resolve the longest leading part that exists; missing folders after it
	// are kept as written, for operations that create them (mkdir -p, a
	// write that makes its folders).
	for k := len(parents); k > 0; k-- {
		resolved, err := h.realPath(parents[:k])
		switch {
		case errors.Is(err, errNoOpenat2):
			return comps, nil
		case errors.Is(err, unix.ENOENT):
			continue
		case err != nil:
			return nil, err
		}
		out := append(resolved, parents[k:]...)
		if h.policy != nil && len(out) >= maxFileDepth {
			return nil, errArchiveLimit
		}
		return append(out, name), nil
	}
	return comps, nil
}

// realPath resolves comps inside the root, following every link, and
// returns the components of the entry it names. A reserved component on the
// way, or in the result, is refused with errDotfile.
func (h *handler) realPath(comps []string) ([]string, error) {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return nil, err
	}
	defer closeFD(rootFD)
	how := unix.OpenHow{
		Flags:   unix.O_PATH | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_IN_ROOT | unix.RESOLVE_NO_MAGICLINKS,
	}
	var fd int
	for {
		fd, err = unix.Openat2(rootFD, strings.Join(comps, "/"), &how)
		if !errors.Is(err, unix.EINTR) && !errors.Is(err, unix.EAGAIN) {
			break
		}
	}
	switch {
	case errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EPERM) && h.noOpenat2(rootFD):
		return nil, errNoOpenat2
	case errors.Is(err, unix.ENOTDIR):
		return nil, fmt.Errorf("%w: %w", errBadPath, err)
	case errors.Is(err, unix.ELOOP):
		return nil, errLinkTraversal
	case err != nil:
		return nil, fmt.Errorf("resolve %q: %w", strings.Join(comps, "/"), err)
	}
	defer closeFD(fd)
	rootReal, err := fdPath(rootFD)
	if err != nil {
		return nil, err
	}
	resolved, err := fdPath(fd)
	if err != nil {
		return nil, err
	}
	out, err := relComponents(rootReal, resolved)
	if err != nil {
		return nil, err
	}
	if h.policy != nil && (len(out) > maxFileDepth || !sa.ValidFilePath(relative(out))) {
		return nil, errBadPath
	}
	if hasReservedComponent(strings.Join(out, "/")) {
		return nil, errDotfile
	}
	return out, nil
}

// noOpenat2 reports whether openat2 is refused outright (a seccomp profile
// that answers EPERM for unknown syscalls), by trying it on the root itself.
func (h *handler) noOpenat2(rootFD int) bool {
	fd, err := unix.Openat2(rootFD, ".", &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_IN_ROOT})
	if err != nil {
		return true
	}
	closeFD(fd)
	return false
}

// fdPath returns the path the kernel holds for fd.
func fdPath(fd int) (string, error) {
	p, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
	if err != nil {
		return "", fmt.Errorf("read descriptor path: %w", err)
	}
	return filepath.Clean(p), nil
}

// followed is components() followed by followComponents.
func (h *handler) followed(rel string, final bool) ([]string, error) {
	comps, err := h.components(rel)
	if err != nil {
		return nil, err
	}
	return h.followComponents(comps, final)
}
