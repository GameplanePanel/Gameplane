package files

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/GameplanePanel/gameplane/agent/internal/filepublish"
	"golang.org/x/sys/unix"
)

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
