package files

import (
	"errors"
	"fmt"
	"slices"

	"golang.org/x/sys/unix"
)

// legacyAgentIDs are the uids and gids agents ran as: 65532 (distroless
// nonroot, before the agent had its own id) and 643143 (the agent's own id).
var legacyAgentIDs = []int{65532, 643143}

// HandOver gives the game's user every entry below root that an agent wrote
// or that a former game user (fromUIDs) owns, so the game owns its whole data
// folder. An entry whose group is an agent group takes gid (when positive).
// It never follows a symbolic link, leaves the agent's reserved entries alone
// and keeps going past an entry it cannot change: it returns how many entries
// it changed and the first error. A folder whose content could not all be
// handed over keeps its owner, so the agent can still enter it and finish the
// job at a later start. The agent needs the CHOWN capability.
func HandOver(root string, uid, gid int, fromUIDs []int) (int, error) {
	if uid <= 0 {
		return 0, nil
	}
	var uids, gids []int
	for _, id := range slices.Concat(legacyAgentIDs, []int{unix.Getuid()}, fromUIDs) {
		if id > 0 && id != uid {
			uids = append(uids, id)
		}
	}
	for _, id := range append(slices.Clone(legacyAgentIDs), unix.Getgid()) {
		if id > 0 && id != gid {
			gids = append(gids, id)
		}
	}
	return handOverFrom(root, uid, gid, uids, gids)
}

// handOverFrom walks root: entries owned by a uid in fromUIDs take uid, and
// entries in a group of fromGIDs take gid (when positive).
func handOverFrom(root string, uid, gid int, fromUIDs, fromGIDs []int) (int, error) {
	rootFD, err := openRoot(root)
	if err != nil {
		return 0, err
	}
	w := handOver{uid: uid, gid: gid, self: unix.Getuid(), fromUIDs: fromUIDs, fromGIDs: fromGIDs}
	_ = w.dir(rootFD, "") // the root folder itself is never handed over
	return w.changed, w.err
}

type handOver struct {
	uid, gid           int
	self               int // the agent's own uid
	fromUIDs, fromGIDs []int
	changed            int
	err                error
}

// failed reports whether err is set. It keeps the first error other than a
// missing entry (removed while the walk ran), naming what failed on rel.
func (w *handOver) failed(err error, what, rel string) bool {
	if err == nil {
		return false
	}
	if w.err == nil && !missing(err) {
		w.err = fmt.Errorf("%s %q: %w", what, rel, err)
	}
	return true
}

// missing reports whether err only says the entry is gone (removed while the
// walk ran), which leaves nothing to hand over.
func missing(err error) bool { return errors.Is(err, unix.ENOENT) }

// dir hands over every entry of the open folder fd (rel is its path, for
// errors) and closes fd. It reports whether every entry was handed over (or
// needed nothing), so the caller knows whether the folder itself may go.
func (w *handOver) dir(fd int, rel string) bool {
	f, err := fileFromFD(fd, rel)
	if w.failed(err, "open", rel) {
		return missing(err)
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	ok := !w.failed(err, "list", rel)
	for _, name := range names {
		if reservedName(name) {
			continue
		}
		path := name
		if rel != "" {
			path = rel + "/" + name
		}
		// f owns fd and keeps it open until the deferred Close.
		if !w.entry(fd, path, name) {
			ok = false
		}
	}
	return ok
}

// entry hands over one entry of dirFD and, for a folder, what it holds. It
// reports whether the entry and everything below it were handed over (or
// needed nothing).
func (w *handOver) entry(dirFD int, rel, name string) bool {
	var st unix.Stat_t
	if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); w.failed(err, "stat", rel) {
		return missing(err)
	}
	uid, gid := -1, -1
	if slices.Contains(w.fromUIDs, int(st.Uid)) {
		uid = w.uid
	}
	if w.gid > 0 && slices.Contains(w.fromGIDs, int(st.Gid)) {
		gid = w.gid
	}
	// A folder's content goes first: once the folder belongs to the game, an
	// agent-owned 0700 folder would no longer let the agent in. For the same
	// reason a folder whose content was not all handed over keeps its owner
	// and group until a later walk finishes it.
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		fd, err := w.openDir(dirFD, name, int(st.Uid), uid >= 0)
		if errors.Is(err, errNotOurs) {
			return true
		}
		if w.failed(err, "open", rel) {
			return missing(err)
		}
		if !w.dir(fd, rel) {
			return false
		}
	}
	if uid < 0 && gid < 0 {
		return true
	}
	if err := unix.Fchownat(dirFD, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); w.failed(err, "chown", rel) {
		return missing(err)
	}
	w.changed++
	return true
}

// errNotOurs marks a folder the agent cannot enter and has nothing to hand
// over in: its owner is neither an agent id nor a former game uid.
var errNotOurs = errors.New("folder of another user")

// openDir opens the folder name of dirFD (owned by owner) for the walk. The
// agent holds CHOWN but no right to read other users' folders, so:
//   - a folder it moves (moving) but cannot enter, such as a 0700 folder of
//     the former game uid, first becomes the agent's own; it goes to the game
//     once its content is done, and stays the agent's until then;
//   - a folder it cannot enter and does not move (the game's own, including
//     one an earlier walk finished) is left alone: errNotOurs. Everything the
//     agent or a former game uid wrote was moved before its folder was, so a
//     repeated walk never stops on finished work.
func (w *handOver) openDir(dirFD int, name string, owner int, moving bool) (int, error) {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := openat(dirFD, name, flags, 0)
	if !errors.Is(err, unix.EACCES) {
		return fd, err
	}
	if !moving {
		return -1, errNotOurs
	}
	if owner == w.self {
		return -1, err
	}
	if err := unix.Fchownat(dirFD, name, w.self, -1, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return -1, fmt.Errorf("take folder to enter it: %w", err)
	}
	return openat(dirFD, name, flags, 0)
}
