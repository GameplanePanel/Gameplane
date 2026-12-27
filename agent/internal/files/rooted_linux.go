package files

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/filepublish"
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

// createTemp creates a fresh 0o600 temp file named prefix+random in dirFD,
// never following a symlink. It is opened for reading too, so an edit
// session can read back what it wrote.
func createTemp(dirFD int, prefix string) (*os.File, string, error) {
	for range 16 {
		name := prefix + rand.Text()
		fd, err := openat(dirFD, name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err == nil {
			f, ferr := fileFromFD(fd, name)
			return f, name, ferr
		}
		if !errors.Is(err, unix.EEXIST) {
			return nil, "", fmt.Errorf("create temp file: %w", err)
		}
	}
	return nil, "", fmt.Errorf("create temp file: %w", unix.EEXIST)
}

type storeMode uint8

const (
	storeReplace storeMode = iota
	storeCreate
	storeExisting
)

// Fill, apply access metadata and sync in the pinned destination directory.
// An exclusive create cannot overwrite any entry, even a dangling symlink.
func (h *handler) storeFile(dirFD int, parents []string, name, prefix string, mode storeMode, fill func(io.Writer) error) error {
	var access fileAccess
	var err error
	p := strings.TrimPrefix(entryPath(parents, name), "/")
	if h.policy != nil {
		if (h.operation == "upload" || h.operation == "stream" || h.operation == "editopen") && !h.allowed(p, "upload") {
			return os.ErrPermission
		}
		// The final publication still enforces absence after this early probe.
		var st unix.Stat_t
		err = unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		switch {
		case errors.Is(err, unix.ENOENT) && mode == storeExisting:
			return os.ErrNotExist
		case errors.Is(err, unix.ENOENT):
			if !h.allowed(p, "create", "list") {
				return os.ErrPermission
			}
			mode = storeCreate
		case err != nil:
			return err
		case mode == storeCreate:
			if !h.allowed(p, "create", "list") {
				return os.ErrPermission
			}
		default:
			if !h.allowed(p, "write", "read") || st.Mode&unix.S_IFMT != unix.S_IFREG || !h.allowsInode(&st) {
				return os.ErrPermission
			}
		}
	}
	if mode == storeCreate {
		// This probe avoids copying a body for an existing name. It never
		// opens the entry or inspects a symlink target; the commit syscall,
		// rather than this probe, enforces absence against concurrent writes.
		h.fire("stat", parents, name)
		var st unix.Stat_t
		err = unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			return errFileExists
		}
		if !errors.Is(err, unix.ENOENT) {
			return err
		}
		// The empty access policy applies 0644 and removes inherited access ACLs.
	} else {
		access, err = h.destAccess(dirFD, parents, name)
		if err != nil {
			return err
		}
		if mode == storeExisting && !access.exists {
			return os.ErrNotExist
		}
		if h.policy != nil && (!access.exists || !h.allowsInode(&access.stat)) {
			return errPreserveAccess
		}
	}
	tmp, tmpName, err := createTemp(dirFD, prefix)
	if err != nil {
		return err
	}
	var staged fileAccess
	abort := func(cause error) error {
		if !staged.exists {
			staged.exists = unix.Fstat(int(tmp.Fd()), &staged.stat) == nil
		}
		_ = tmp.Close()
		if staged.exists {
			filepublish.Discard(dirFD, tmpName, &staged.stat)
		}
		return cause
	}
	if err = fill(tmp); err != nil {
		return abort(err)
	}
	if h.preserveAccess != nil {
		err = h.preserveAccess(tmp, access)
	} else {
		err = access.apply(tmp)
	}
	if err == nil && !access.exists {
		// A new file joins the shared group; a replaced one keeps the
		// owner access restored above.
		err = h.shareNew(int(tmp.Fd()), sharedFileMode)
	}
	if err != nil {
		return abort(fmt.Errorf("%w: %w", errPreserveAccess, err))
	}
	if err = tmp.Sync(); err != nil {
		return abort(fmt.Errorf("sync %q: %w", name, err))
	}
	// The game shares this directory. Do not publish a name it substituted
	// for our temporary file, or an inode with a second, unreviewed name.
	if err = unix.Fstat(int(tmp.Fd()), &staged.stat); err != nil {
		return abort(fmt.Errorf("stat staged file: %w", err))
	}
	staged.exists = true
	if err = tmp.Close(); err != nil {
		return abort(fmt.Errorf("close %q: %w", name, err))
	}
	h.fire("commit", parents, name)
	if h.policy != nil || mode == storeCreate {
		if err := h.checkStaged(dirFD, parents, tmpName, staged); err != nil {
			return abort(err)
		}
	}
	if mode == storeCreate {
		if err = h.publishNew(dirFD, parents, tmpName, name, staged); err != nil {
			if errors.Is(err, unix.EEXIST) {
				return abort(errFileExists)
			}
			return abort(fmt.Errorf("create %q: %w", name, err))
		}
		return nil
	}
	if !access.unchanged(dirFD, name, h.policy == nil) {
		return abort(fmt.Errorf("%w: destination changed during upload", errPreserveAccess))
	}
	if err = unix.Renameat(dirFD, tmpName, dirFD, name); err != nil {
		return abort(fmt.Errorf("rename %q: %w", name, err))
	}
	return nil
}

func (h *handler) checkStaged(dirFD int, parents []string, tmpName string, staged fileAccess) error {
	if h.ctx != nil && h.ctx.Err() != nil {
		return h.ctx.Err()
	}
	if staged.stat.Nlink != 1 || !staged.unchanged(dirFD, tmpName, false) ||
		h.policy != nil && !h.currentParent(dirFD, parents) {
		return os.ErrPermission
	}
	if h.ctx != nil {
		return h.ctx.Err()
	}
	return nil
}

func (h *handler) publishNew(dirFD int, parents []string, tmpName, name string, staged fileAccess) error {
	rename := h.volume().renameat2
	if rename == nil {
		rename = unix.Renameat2
	}
	err := rename(dirFD, tmpName, dirFD, name, unix.RENAME_NOREPLACE)
	if !filepublish.Unsupported(err) {
		return err
	}
	// Some network volumes refuse flagged renames. Link only the pinned
	// upload. The kernel still rejects a name claimed during the transfer.
	return filepublish.Link(dirFD, tmpName, name, func(st *unix.Stat_t) error {
		if st.Dev != staged.stat.Dev || st.Ino != staged.stat.Ino || st.Ctim != staged.stat.Ctim {
			return os.ErrPermission
		}
		return h.checkStaged(dirFD, parents, tmpName, staged)
	})
}

// A long-running transfer keeps a descriptor even if the game moves its
// directory. Refuse publication when that directory no longer occupies the
// authorized path. The actual rename still goes through the pinned descriptor.
func (h *handler) currentParent(dirFD int, parents []string) bool {
	root, err := openRoot(h.root)
	if err != nil {
		return false
	}
	defer closeFD(root)
	current, err := h.walkDirs(root, parents, false, false)
	if err != nil {
		return false
	}
	defer closeFD(current)
	var before, now unix.Stat_t
	return unix.Fstat(dirFD, &before) == nil && unix.Fstat(current, &now) == nil &&
		before.Dev == now.Dev && before.Ino == now.Ino
}

// A missing parent implies a new file. An overwrite-only caller may use
// existing parents, but cannot cause mkdir side effects on a refused write.
func (h *handler) writeParent(rootFD int, parents []string, name string, create bool) (int, error) {
	if create && h.policy != nil && !h.allowed(strings.TrimPrefix(entryPath(parents, name), "/"), "create", "list") {
		fd, err := h.walkDirs(rootFD, parents, false, false)
		if errors.Is(err, unix.ENOENT) {
			return -1, os.ErrPermission
		}
		return fd, err
	}
	return h.walkDirs(rootFD, parents, create, false)
}

// storeIn opens the directory comps (creating missing ancestors when create is
// set) and stores name in it atomically via storeFile.
func (h *handler) storeIn(comps []string, name, prefix string, create bool, mode storeMode, fill func(io.Writer) error) error {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return err
	}
	defer closeFD(rootFD)
	dirFD, err := h.writeParent(rootFD, comps, name, create)
	if err != nil {
		return err
	}
	defer closeFD(dirFD)
	return h.storeFile(dirFD, comps, name, prefix, mode, fill)
}

// writeFile atomically writes the file comps, creating missing ancestors.
func (h *handler) writeFile(comps []string, fill func(io.Writer) error) error {
	if len(comps) == 0 {
		return fmt.Errorf("write root: %w", unix.EISDIR)
	}
	return h.storeIn(parentsOf(comps), comps[len(comps)-1], ".write-", true, storeReplace, fill)
}

// createFile atomically creates the file comps, refusing any existing entry.
func (h *handler) createFile(comps []string, fill func(io.Writer) error) error {
	if len(comps) == 0 {
		return errFileExists
	}
	return h.storeIn(parentsOf(comps), comps[len(comps)-1], ".create-", true, storeCreate, fill)
}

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
