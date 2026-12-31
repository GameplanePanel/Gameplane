package files

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// removeEntry removes the single entry name in dirFD like os.Remove: unlink,
// then rmdir. A symlink is removed as the link it is.
func removeEntry(dirFD int, name string) error {
	uerr := unix.Unlinkat(dirFD, name, 0)
	if uerr == nil {
		return nil
	}
	rerr := unix.Unlinkat(dirFD, name, unix.AT_REMOVEDIR)
	if rerr == nil {
		return nil
	}
	if errors.Is(rerr, unix.ENOTDIR) {
		return uerr
	}
	return rerr
}

// removeOnly removes name as the kind the caller expects, in one unlinkat
// call, so the check cannot race a replacement: removeFile refuses a
// directory with errNotFile and removeDir refuses anything else with
// errNotDir. removeAny is removeEntry.
func removeOnly(dirFD int, name string, kind removeKind) error {
	switch kind {
	case removeFile:
		err := unix.Unlinkat(dirFD, name, 0)
		if errors.Is(err, unix.EISDIR) || (errors.Is(err, unix.EPERM) && isDirAt(dirFD, name)) {
			return errNotFile
		}
		return err
	case removeDir:
		err := unix.Unlinkat(dirFD, name, unix.AT_REMOVEDIR)
		if errors.Is(err, unix.ENOTDIR) {
			return errNotDir
		}
		return err
	default:
		return removeEntry(dirFD, name)
	}
}

// isDirAt reports whether name inside dirFD is a directory, without following
// a symlink. Linux unlink answers EISDIR for a directory, but some filesystems
// answer EPERM, so removeOnly checks which one it was.
func isDirAt(dirFD int, name string) bool {
	var st unix.Stat_t
	return unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR
}

// removePath deletes the entry comps. Non-recursive: unlink/rmdir of the one
// entry, limited to kind. Recursive: refuses (errDotfile) a tree containing
// dot-prefixed entries, then removes the tree through descriptors without
// following symlinks (they are unlinked as links).
func (h *handler) removePath(comps []string, recursive bool, kind removeKind) error {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return err
	}
	defer closeFD(rootFD)
	parentFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// A missing parent was a generic 400 before descriptors; keep it.
			return fmt.Errorf("%w: %w", errBadPath, err)
		}
		return err
	}
	defer closeFD(parentFD)
	parents := parentsOf(comps)
	if !recursive {
		if h.policy != nil {
			checked, err := h.removalType(parentFD, parents, name, "")
			if err != nil {
				return err
			}
			h.fire("remove", parents, name)
			if kind != removeAny && kind != checked {
				return os.ErrPermission
			}
			return removeOnly(parentFD, name, checked)
		}
		h.fire("remove", parents, name)
		return deniedAt(removeOnly(parentFD, name, kind), parents, name)
	}
	if h.policy != nil {
		err = h.entryEffects(parentFD, parents, name, "")
	} else {
		err = h.checkNoDotAt(parentFD, parents, name)
	}
	if err != nil {
		return err
	}
	return h.removeTree(parentFD, parents, name)
}

// deniedError names the entry a delete was refused on by the filesystem, so
// the answer says which path blocked it rather than a bare "forbidden".
type deniedError struct {
	path string
	err  error
}

func (e *deniedError) Error() string { return "permission denied: " + e.path }

func (e *deniedError) Unwrap() error { return e.err }

// deniedAt wraps a permission error for the entry name below parents in a
// deniedError, keeping one an inner call already made (the deepest entry is
// the one that blocked). Any other error is returned as it is.
func deniedAt(err error, parents []string, name string) error {
	var d *deniedError
	if err == nil || !errors.Is(err, os.ErrPermission) || errors.As(err, &d) {
		return err
	}
	return &deniedError{path: strings.Join(append(slices.Clone(parents), name), "/"), err: err}
}

// checkNoDotAt returns errDotfile if the directory tree at name (inside dirFD)
// contains a dot-prefixed entry. Symlinks are not followed.
func (h *handler) checkNoDotAt(dirFD int, parents []string, name string) error {
	return deniedAt(h.checkNoDotIn(dirFD, parents, name), parents, name)
}

// checkNoDotIn is checkNoDotAt without naming a refused entry.
func (h *handler) checkNoDotIn(dirFD int, parents []string, name string) error {
	var st unix.Stat_t
	err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %q: %w", name, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil
	}
	fd, err := h.openChild(dirFD, parents, name, dirFlags)
	if err != nil {
		return err
	}
	defer closeFD(fd)
	here := append(slices.Clone(parents), name)
	return visitNames(fd, func(n string) error {
		if reservedName(n) {
			return errDotfile
		}
		return h.checkNoDotAt(fd, here, n)
	})
}

// removeTree removes name inside dirFD, recursing into real directories only.
// A missing entry is not an error (os.RemoveAll semantics).
func (h *handler) removeTree(dirFD int, parents []string, name string) error {
	err := h.removeTreeIn(dirFD, parents, name)
	// A denied descendant may be hidden from a scoped caller.
	if h.policy != nil {
		return err
	}
	return deniedAt(err, parents, name)
}

// removeTreeIn is removeTree without naming a refused entry.
func (h *handler) removeTreeIn(dirFD int, parents []string, name string) error {
	kind, err := h.removalType(dirFD, parents, name, "")
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat %q: %w", name, err)
	}
	if kind == removeFile {
		err = unix.Unlinkat(dirFD, name, 0)
		if err != nil && !errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("remove %q: %w", name, err)
		}
		return nil
	}
	fd, err := h.openChild(dirFD, parents, name, dirFlags)
	if err != nil {
		return err
	}
	err = h.removeChildren(fd, append(slices.Clone(parents), name))
	closeFD(fd)
	if err != nil {
		return err
	}
	err = unix.Unlinkat(dirFD, name, unix.AT_REMOVEDIR)
	if err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("remove %q: %w", name, err)
	}
	return nil
}

// removeChildren removes every entry of the directory open as fd. A
// reserved entry created after the pre-check stops the removal.
func (h *handler) removeChildren(fd int, path []string) error {
	return visitNames(fd, func(n string) error {
		if reservedName(n) {
			return errDotfile
		}
		return h.removeTree(fd, path, n)
	})
}
