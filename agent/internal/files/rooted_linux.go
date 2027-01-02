package files

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// This file holds every filesystem operation of the file browser. They all
// run relative to a directory descriptor opened on the data root: each path
// component is opened with openat(O_NOFOLLOW) so a symlink at any component is
// refused instead of followed, and reads, writes, creates and deletes go
// through the descriptors they obtained rather than re-opening a path string.
// A directory or file swapped for a symlink after the request was validated
// therefore cannot redirect the operation outside the root.

const (
	// dirFlags opens a directory component: no symlink at the last component,
	// must be a directory.
	dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	// fileFlags opens a final component for reading: no symlink. O_NONBLOCK
	// keeps a FIFO the game container planted from blocking the open (and the
	// request) forever; callers then refuse anything but a regular file.
	fileFlags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC
)

// errLinkTraversal is returned when a path component is a symlink. It wraps
// errPathOutOfRoot so it is echoed to the client as a 400 and the body still
// contains "escapes root".
var errLinkTraversal = fmt.Errorf("%w (symbolic link in path)", errPathOutOfRoot)

// errBadPath marks an ancestor component that is not a directory. It is not
// echoed (generic 400 "bad request"), matching the old EvalSymlinks ENOTDIR
// behaviour.
var errBadPath = errors.New("path component is not a directory")

// fire invokes the test seam, if any.
func (h *handler) fire(stage string, parents []string, name string) {
	if h.beforeOpen == nil {
		return
	}
	h.beforeOpen(stage, strings.Join(parents, "/"), name)
}

// openat is unix.Openat retried on EINTR.
func openat(dirFD int, name string, flags int, mode uint32) (int, error) {
	for {
		fd, err := unix.Openat(dirFD, name, flags, mode)
		if !errors.Is(err, unix.EINTR) {
			return fd, err
		}
	}
}

// closeFD closes a descriptor, ignoring the error (read-only directory
// descriptors; there is nothing useful to do with it).
func closeFD(fd int) {
	_ = unix.Close(fd)
}

// fileFromFD wraps fd, returned by a successful openat, in an *os.File. A
// successful openat never yields a negative descriptor; the guard keeps the
// int to uintptr conversion provably in range (gosec G115).
func fileFromFD(fd int, name string) (*os.File, error) {
	if fd < 0 {
		return nil, fmt.Errorf("open %q: %w", name, unix.EBADF)
	}
	return os.NewFile(uintptr(fd), name), nil
}

// openRoot opens the configured data root. The root path is operator-supplied
// and trusted (it may legitimately be reached through a symlink), so it is the
// only component that is followed.
func openRoot(root string) (int, error) {
	fd, err := openat(unix.AT_FDCWD, root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open root: %w", err)
	}
	return fd, nil
}

// relComponents returns the components of abs below root (nil for the root
// itself) or errPathOutOfRoot if abs is not below root.
func relComponents(root, abs string) ([]string, error) {
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return nil, errPathOutOfRoot
	}
	if rel == "." {
		return nil, nil
	}
	return strings.Split(rel, string(os.PathSeparator)), nil
}

// parentsOf returns all but the last of comps.
func parentsOf(comps []string) []string {
	if len(comps) == 0 {
		return nil
	}
	return comps[:len(comps)-1]
}

// entryPath is the client-visible path of name inside the directory comps.
func entryPath(comps []string, name string) string {
	return "/" + strings.Join(append(slices.Clone(comps), name), "/")
}

// fileModeFromStat converts a stat(2) mode word to an os.FileMode, matching
// what os.Lstat reports.
func fileModeFromStat(m uint32) os.FileMode {
	mode := os.FileMode(m & 0o777)
	switch m & unix.S_IFMT {
	case unix.S_IFBLK:
		mode |= os.ModeDevice
	case unix.S_IFCHR:
		mode |= os.ModeDevice | os.ModeCharDevice
	case unix.S_IFDIR:
		mode |= os.ModeDir
	case unix.S_IFIFO:
		mode |= os.ModeNamedPipe
	case unix.S_IFLNK:
		mode |= os.ModeSymlink
	case unix.S_IFSOCK:
		mode |= os.ModeSocket
	}
	if m&unix.S_ISGID != 0 {
		mode |= os.ModeSetgid
	}
	if m&unix.S_ISUID != 0 {
		mode |= os.ModeSetuid
	}
	if m&unix.S_ISVTX != 0 {
		mode |= os.ModeSticky
	}
	return mode
}

// symlinkError builds the error for a refused symlink at name inside dirFD
// (reached through parents). The link is never followed; its target is read
// only to pick the message: a target lexically below a dot-prefixed component
// is reported as errDotfile (so the response matches a direct request for that
// dotfile), anything else as errLinkTraversal.
func (h *handler) symlinkError(dirFD int, parents []string, name string) error {
	if h.policy != nil && !h.followLinks {
		// The target may be outside the caller's selectors. Do not even
		// inspect its spelling to choose a more specific error.
		return os.ErrPermission
	}
	buf := make([]byte, 4096)
	n, err := unix.Readlinkat(dirFD, name, buf)
	if err != nil || n <= 0 {
		return errLinkTraversal
	}
	target := string(buf[:n])
	var abs string
	if filepath.IsAbs(target) {
		abs = filepath.Clean(target)
	} else {
		abs = filepath.Join(h.root, filepath.Join(parents...), target)
	}
	rel, err := filepath.Rel(h.root, abs)
	if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) &&
		hasReservedComponent(filepath.ToSlash(rel)) {
		return errDotfile
	}
	return errLinkTraversal
}

// openChild opens name inside dirFD with the given flags (dirFlags or
// fileFlags, both O_NOFOLLOW). A symlink at name is refused with a
// symlinkError; Linux reports it as ELOOP or, together with O_DIRECTORY, as
// ENOTDIR, so both are disambiguated with an lstat-style fstatat.
func (h *handler) openChild(dirFD int, parents []string, name string, flags int) (int, error) {
	h.fire("open", parents, name)
	fd, err := openat(dirFD, name, flags, 0)
	if err == nil {
		if h.policy != nil && flags == fileFlags {
			var st unix.Stat_t
			if unix.Fstat(fd, &st) != nil || !h.allowsInode(&st) {
				closeFD(fd)
				return -1, os.ErrPermission
			}
		}
		return fd, nil
	}
	if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR) {
		var st unix.Stat_t
		if serr := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); serr == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
			return -1, h.symlinkError(dirFD, parents, name)
		}
	}
	return -1, fmt.Errorf("open %q: %w", name, err)
}

// walkDirs opens the directory comps below rootFD, one openat per component,
// and returns a new descriptor for it (the caller closes it; rootFD stays
// open). With create, missing directories are created with mkdirat. target
// says comps ends at the operation's own target (mkdir/upload), so ENOTDIR at
// the last component is a plain error instead of a bad ancestor.
func (h *handler) walkDirs(rootFD int, comps []string, create, target bool) (int, error) {
	cur, err := openat(rootFD, ".", dirFlags, 0)
	if err != nil {
		return -1, fmt.Errorf("open root dir: %w", err)
	}
	checked := false
	for i, name := range comps {
		next, oerr := h.openChild(cur, comps[:i], name, dirFlags)
		if errors.Is(oerr, unix.ENOENT) && create {
			// Validate the entire missing suffix before creating its first
			// directory. This request's selector projection is immutable.
			if h.policy != nil && !checked {
				for j := i + 1; j <= len(comps); j++ {
					if !h.allowed(relative(comps[:j]), "mkdir", "list") {
						closeFD(cur)
						return -1, os.ErrPermission
					}
				}
				checked = true
			}
			if h.policy != nil && h.ctx.Err() != nil {
				closeFD(cur)
				return -1, os.ErrPermission
			}
			merr := unix.Mkdirat(cur, name, dirMode)
			if merr != nil && !errors.Is(merr, unix.EEXIST) {
				closeFD(cur)
				return -1, fmt.Errorf("mkdir %q: %w", name, merr)
			}
			next, oerr = h.openChild(cur, comps[:i], name, dirFlags)
			if merr == nil && oerr == nil {
				// Only a folder this call made joins the shared group.
				if serr := h.shareNew(next, sharedDirMode); serr != nil {
					closeFD(next)
					closeFD(cur)
					return -1, fmt.Errorf("mkdir %q: %w", name, serr)
				}
			}
		}
		closeFD(cur)
		if oerr != nil {
			isTarget := target && i == len(comps)-1
			if errors.Is(oerr, unix.ENOTDIR) && !isTarget {
				return -1, fmt.Errorf("%w: %w", errBadPath, oerr)
			}
			return -1, oerr
		}
		cur = next
	}
	return cur, nil
}

// locate opens the directory that holds the last component of comps and
// returns it with that component's name. For the root itself (no components)
// it returns the root directory and an empty name.
func (h *handler) locate(rootFD int, comps []string) (int, string, error) {
	if len(comps) == 0 {
		fd, err := h.walkDirs(rootFD, nil, false, false)
		return fd, "", err
	}
	fd, err := h.walkDirs(rootFD, parentsOf(comps), false, false)
	return fd, comps[len(comps)-1], err
}

// visitNames reads only a bounded batch per open directory. Descendant
// checks may have to inspect a whole subtree before a single mutation.
func visitNames(fd int, visit func(string) error) error {
	rd, err := openat(fd, ".", dirFlags, 0)
	if err != nil {
		return fmt.Errorf("reopen directory: %w", err)
	}
	f, err := fileFromFD(rd, ".")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	for {
		names, err := f.Readdirnames(128)
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read directory: %w", err)
		}
		for _, name := range names {
			if err := visit(name); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
	}
}

// listDir returns visible (non-reserved) entries, directories first and then files,
// with each group sorted by name.
func (h *handler) listDir(comps []string) ([]Entry, error) {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return nil, err
	}
	defer closeFD(rootFD)
	parentFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		return nil, err
	}
	defer closeFD(parentFD)
	dirFD := parentFD
	if name != "" {
		dirFD, err = h.openChild(parentFD, parentsOf(comps), name, dirFlags)
		if err != nil {
			return nil, err
		}
		defer closeFD(dirFD)
	}
	out := make([]Entry, 0)
	err = visitNames(dirFD, func(n string) error {
		if h.policy != nil && h.ctx.Err() != nil {
			return h.ctx.Err()
		}
		if reservedName(n) {
			return nil
		}
		path := entryPath(comps, n)
		location := strings.TrimPrefix(path, "/")
		visible := h.allowed(location, "list")
		if !visible && !h.policy.Reachable("files.list", location) {
			return nil
		}
		var st unix.Stat_t
		err := unix.Fstatat(dirFD, n, &st, unix.AT_SYMLINK_NOFOLLOW)
		// A name may disappear between Readdirnames and the stat. Other
		// filesystem errors must not look like a successful partial list.
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("stat directory entry: %w", err)
		}
		if !h.allowsInode(&st) {
			return nil
		}
		mode := fileModeFromStat(st.Mode)
		if !visible {
			if mode.IsDir() {
				out = append(out, Entry{Name: n, Path: path, Dir: true})
			}
			return nil
		}
		out = append(out, Entry{
			Name: n, Path: path, Size: st.Size, Mode: mode.String(), Dir: mode.IsDir(),
			ModTime: time.Unix(st.Mtim.Unix()).UTC().Format(time.RFC3339),
			UID:     st.Uid, GID: st.Gid,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(out, func(a, b Entry) int {
		if a.Dir == b.Dir {
			return strings.Compare(a.Name, b.Name)
		}
		if a.Dir {
			return -1
		}
		return 1
	})
	return out, nil
}

// openFile opens the file (or directory) comps for reading without following
// a symlink at any component. The caller closes the returned file.
func (h *handler) openFile(comps []string) (*os.File, error) {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return nil, err
	}
	defer closeFD(rootFD)
	parentFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		return nil, err
	}
	defer closeFD(parentFD)
	if name == "" {
		name = "." // the root directory itself
	}
	fd, err := h.openChild(parentFD, parentsOf(comps), name, fileFlags)
	if err != nil {
		return nil, err
	}
	return fileFromFD(fd, name)
}

// makeDirs creates the directory comps (and any missing ancestors), the
// descriptor-relative equivalent of os.MkdirAll.
func (h *handler) makeDirs(comps []string) error {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return err
	}
	defer closeFD(rootFD)
	fd, err := h.walkDirs(rootFD, comps, true, true)
	if err != nil {
		return err
	}
	closeFD(fd)
	return nil
}
