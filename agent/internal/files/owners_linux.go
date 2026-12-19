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
// it changed and the first error. The agent needs the CHOWN capability.
func HandOver(root string, uid, gid int, fromUIDs []int) (int, error) {
	if uid <= 0 {
		return 0, nil
	}
	if gid <= 0 {
		gid = -1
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
	w := handOver{uid: uid, gid: gid, fromUIDs: fromUIDs, fromGIDs: fromGIDs}
	w.dir(rootFD, "")
	return w.changed, w.err
}

type handOver struct {
	uid, gid           int
	fromUIDs, fromGIDs []int
	changed            int
	err                error
}

// fail keeps the first error.
func (w *handOver) fail(err error) {
	if w.err == nil {
		w.err = err
	}
}

// dir hands over every entry of the open folder fd (rel is its path, for
// errors) and closes fd.
func (w *handOver) dir(fd int, rel string) {
	f, err := fileFromFD(fd, rel)
	if err != nil {
		w.fail(err)
		return
	}
	defer func() { _ = f.Close() }()
	names, err := f.Readdirnames(-1)
	if err != nil {
		w.fail(fmt.Errorf("list %q: %w", rel, err))
	}
	for _, name := range names {
		if reservedName(name) {
			continue
		}
		path := name
		if rel != "" {
			path = rel + "/" + name
		}
		// f owns fd and keeps it open until the deferred Close.
		w.entry(fd, path, name)
	}
}

// entry hands over one entry of dirFD and, for a folder, what it holds.
func (w *handOver) entry(dirFD int, rel, name string) {
	var st unix.Stat_t
	if err := unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if !errors.Is(err, unix.ENOENT) {
			w.fail(fmt.Errorf("stat %q: %w", rel, err))
		}
		return
	}
	uid, gid := -1, -1
	if slices.Contains(w.fromUIDs, int(st.Uid)) {
		uid = w.uid
	}
	if w.gid > 0 && slices.Contains(w.fromGIDs, int(st.Gid)) {
		gid = w.gid
	}
	if uid >= 0 || gid >= 0 {
		if err := unix.Fchownat(dirFD, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			w.fail(fmt.Errorf("chown %q: %w", rel, err))
		} else {
			w.changed++
		}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return
	}
	fd, err := openat(dirFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		if !errors.Is(err, unix.ENOENT) {
			w.fail(fmt.Errorf("open %q: %w", rel, err))
		}
		return
	}
	w.dir(fd, rel)
}
