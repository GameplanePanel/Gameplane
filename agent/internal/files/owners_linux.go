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
	return handOverIDs(root, uid, gid, fromUIDs, false)
}

// HandOverBeforeStart is HandOver for a pod whose game has not started (the
// owner-move init container). It also enters the game's own folders that the
// agent cannot read, by taking each for the time of the walk and giving it
// back, so former-uid files that an older walk left behind such a folder are
// found and moved too. While the game runs that would lock it out of its own
// folders, so HandOver skips them.
func HandOverBeforeStart(root string, uid, gid int, fromUIDs []int) (int, error) {
	return handOverIDs(root, uid, gid, fromUIDs, true)
}

func handOverIDs(root string, uid, gid int, fromUIDs []int, beforeStart bool) (int, error) {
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
	return handOverWalk(root, uid, gid, uids, gids, beforeStart)
}

// handOverFrom walks root: entries owned by a uid in fromUIDs take uid, and
// entries in a group of fromGIDs take gid (when positive).
func handOverFrom(root string, uid, gid int, fromUIDs, fromGIDs []int) (int, error) {
	return handOverWalk(root, uid, gid, fromUIDs, fromGIDs, false)
}

func handOverWalk(root string, uid, gid int, fromUIDs, fromGIDs []int, beforeStart bool) (int, error) {
	rootFD, err := openRoot(root)
	if err != nil {
		return 0, err
	}
	w := handOver{uid: uid, gid: gid, self: unix.Getuid(), fromUIDs: fromUIDs, fromGIDs: fromGIDs, beforeStart: beforeStart}
	_ = w.dir(rootFD, "") // the root folder itself is never handed over
	return w.changed, w.err
}

type handOver struct {
	uid, gid           int
	self               int  // the agent's own uid
	beforeStart        bool // the game is not running (HandOverBeforeStart)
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
		fd, took, err := w.openDir(dirFD, name, int(st.Uid), uid >= 0)
		if errors.Is(err, errNotOurs) {
			return true
		}
		if took && uid < 0 {
			// A game folder taken only to look inside goes back to the game.
			uid = w.uid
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

// errNotOurs marks a folder the walk cannot enter and leaves alone.
var errNotOurs = errors.New("folder of another user")

// openDir opens the folder name of dirFD (owned by owner) for the walk. The
// agent holds CHOWN but no right to read other users' folders, so:
//   - a folder it moves (moving) but cannot enter, such as a 0700 folder of
//     the former game uid, first becomes the agent's own; it goes to the game
//     once its content is done, and stays the agent's until then;
//   - before the game starts, a game folder it cannot enter is taken the same
//     way and given back to the game once its content is done (took), since
//     an older walk may have handed it over with former-uid files inside;
//   - any other folder it cannot enter is left alone: errNotOurs. That covers
//     the game's own folders while the game runs (taking one would lock the
//     game out) and folders of other users. This walk moves everything inside
//     a folder before the folder, so a repeated walk never stops on its own
//     finished work.
func (w *handOver) openDir(dirFD int, name string, owner int, moving bool) (int, bool, error) {
	const flags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := openat(dirFD, name, flags, 0)
	if !errors.Is(err, unix.EACCES) {
		return fd, false, err
	}
	if !moving && (!w.beforeStart || owner != w.uid) {
		return -1, false, errNotOurs
	}
	if owner == w.self {
		return -1, false, err
	}
	if err := unix.Fchownat(dirFD, name, w.self, -1, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return -1, false, fmt.Errorf("take folder to enter it: %w", err)
	}
	fd, err = openat(dirFD, name, flags, 0)
	return fd, true, err
}
