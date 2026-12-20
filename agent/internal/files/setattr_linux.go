package files

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	"golang.org/x/sys/unix"
)

// errBadAttr refuses a setattr value that is malformed or not allowed, such
// as a setuid bit. Like errBadPath it is answered with a generic 400.
var errBadAttr = errors.New("invalid attribute")

// setattrReq is one parsed /files/setattr request. A field left unset keeps
// the entry's current value.
type setattrReq struct {
	mode         uint32
	hasMode      bool
	atime, mtime int64
	hasAtime     bool
	hasMtime     bool
	size         int64
	hasSize      bool
}

// parseSetattr reads mode (octal permission bits, at most 0777), atime and
// mtime (Unix seconds) and size (bytes) from the query.
func parseSetattr(get func(string) string, maxSize int64) (setattrReq, error) {
	var r setattrReq
	if v := get("mode"); v != "" {
		m, err := strconv.ParseUint(v, 8, 32)
		if err != nil || m&^0o777 != 0 {
			return r, fmt.Errorf("%w: mode %q", errBadAttr, v)
		}
		r.mode, r.hasMode = uint32(m), true
	}
	parseTime := func(key string) (int64, bool, error) {
		v := get(key)
		if v == "" {
			return 0, false, nil
		}
		t, err := strconv.ParseInt(v, 10, 64)
		if err != nil || t < 0 {
			return 0, false, fmt.Errorf("%w: %s %q", errBadAttr, key, v)
		}
		return t, true, nil
	}
	var err error
	if r.atime, r.hasAtime, err = parseTime("atime"); err != nil {
		return r, err
	}
	if r.mtime, r.hasMtime, err = parseTime("mtime"); err != nil {
		return r, err
	}
	if v := get("size"); v != "" {
		s, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil || s < 0 {
			return r, fmt.Errorf("%w: size %q", errBadAttr, v)
		}
		if s > maxSize {
			return r, errTooLarge
		}
		r.size, r.hasSize = s, true
	}
	return r, nil
}

// errTooLarge refuses a size beyond the upload limit.
var errTooLarge = errors.New("size exceeds the upload limit")

// setattr changes the permission bits, the access and modification times
// and/or the size of one entry: POST /files/setattr?path=&mode=&atime=&mtime=&size=.
// A symbolic link at the end of path is followed inside the data root
// unless nofollow=true; it never recurses. The size applies first and
// the times last, so a truncate does not overwrite the times just set. A
// folder keeps its setgid bit (the shared group of new entries).
func (h *handler) setattr(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	// nofollow=true changes a link's own times (lsetstat); mode and size
	// always apply to a file or folder.
	var comps []string
	var err error
	if q.Get("nofollow") == "true" {
		comps, err = h.followed(q.Get("path"), false)
	} else {
		comps, err = h.followedTarget(q.Get("path"))
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	r, err := parseSetattr(q.Get, h.maxUploadBytes)
	if err == nil {
		err = h.setattrPath(comps, r)
	}
	switch {
	case errors.Is(err, errBadAttr):
		http.Error(w, "invalid attribute", http.StatusBadRequest)
	case errors.Is(err, errTooLarge):
		http.Error(w, errTooLarge.Error(), http.StatusRequestEntityTooLarge)
	case err != nil:
		h.fail(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handler) setattrPath(comps []string, r setattrReq) error {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return err
	}
	defer closeFD(rootFD)
	dirFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		return err
	}
	defer closeFD(dirFD)
	parents := parentsOf(comps)
	if name != "" {
		h.fire("setattr", parents, name)
	}
	if r.hasSize {
		if err := h.truncateAt(dirFD, parents, name, r.size); err != nil {
			return err
		}
	}
	if r.hasMode {
		if name == "" {
			// The data root is the game's own folder: a mode change could
			// lock the game or the agent out of it.
			return fmt.Errorf("%w: data root mode", os.ErrPermission)
		}
		if err := h.chmodAt(dirFD, parents, name, r.mode); err != nil {
			return err
		}
	}
	if r.hasAtime || r.hasMtime {
		ts := []unix.Timespec{{Nsec: unix.UTIME_OMIT}, {Nsec: unix.UTIME_OMIT}}
		if r.hasAtime {
			ts[0] = unix.Timespec{Sec: r.atime}
		}
		if r.hasMtime {
			ts[1] = unix.Timespec{Sec: r.mtime}
		}
		target := name
		if target == "" {
			target = "."
		}
		if err := unix.UtimesNanoAt(dirFD, target, ts, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("set times %q: %w", name, err)
		}
	}
	return nil
}

// openEntry opens name in dirFD without following a symlink, or dirFD itself
// for the root (empty name), and returns a descriptor the caller closes with
// its stat. Only regular files and directories are returned.
func (h *handler) openEntry(dirFD int, parents []string, name string, flags int) (int, unix.Stat_t, error) {
	var st unix.Stat_t
	var fd int
	var err error
	if name == "" {
		fd, err = openat(dirFD, ".", dirFlags, 0)
	} else {
		fd, err = h.openChild(dirFD, parents, name, flags)
	}
	if err != nil {
		return -1, st, err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		closeFD(fd)
		return -1, st, fmt.Errorf("stat %q: %w", name, err)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG, unix.S_IFDIR:
		return fd, st, nil
	default:
		closeFD(fd)
		return -1, st, fmt.Errorf("%w: not a regular file or directory", errBadPath)
	}
}

// chmodAt sets the permission bits of one entry through a descriptor, so a
// symlink swapped in after the walk is never followed. The setgid bit of a
// folder is kept; setuid, setgid on files and sticky are never set.
//
// The entry is opened with O_PATH, so changing the mode of a file the agent
// owns but may not read (after a chmod 000, say) still works. A descriptor
// opened that way can't be passed to fchmod, so the change goes through its
// /proc/self/fd name, which names exactly the opened entry.
func (h *handler) chmodAt(dirFD int, parents []string, name string, mode uint32) error {
	fd, st, err := h.openPathEntry(dirFD, parents, name)
	if err != nil {
		return err
	}
	defer closeFD(fd)
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		mode |= st.Mode & unix.S_ISGID
	}
	if err := unix.Fchmodat(unix.AT_FDCWD, "/proc/self/fd/"+strconv.Itoa(fd), mode, 0); err != nil {
		return fmt.Errorf("chmod %q: %w", name, err)
	}
	return nil
}

// openPathEntry opens one regular file or folder with O_PATH|O_NOFOLLOW: no
// read or write access is needed, and a symbolic link is refused like
// openChild refuses it.
func (h *handler) openPathEntry(dirFD int, parents []string, name string) (int, unix.Stat_t, error) {
	var st unix.Stat_t
	if name == "" {
		fd, err := openat(dirFD, ".", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return -1, st, err
		}
		if err := unix.Fstat(fd, &st); err != nil {
			closeFD(fd)
			return -1, st, fmt.Errorf("stat root: %w", err)
		}
		return fd, st, nil
	}
	h.fire("open", parents, name)
	fd, err := openat(dirFD, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, st, fmt.Errorf("open %q: %w", name, err)
	}
	if err := unix.Fstat(fd, &st); err != nil {
		closeFD(fd)
		return -1, st, fmt.Errorf("stat %q: %w", name, err)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFREG, unix.S_IFDIR:
		return fd, st, nil
	case unix.S_IFLNK:
		closeFD(fd)
		return -1, st, h.symlinkError(dirFD, parents, name)
	default:
		closeFD(fd)
		return -1, st, fmt.Errorf("%w: not a regular file or directory", errBadPath)
	}
}

// truncateAt sets the size of one regular file in place.
func (h *handler) truncateAt(dirFD int, parents []string, name string, size int64) error {
	if name == "" {
		return errNotFile
	}
	fd, st, err := h.openEntry(dirFD, parents, name, unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC)
	if err != nil {
		if errors.Is(err, unix.EISDIR) {
			return errNotFile
		}
		return err
	}
	defer closeFD(fd)
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errNotFile
	}
	if size > st.Size {
		res, err := h.volume().reserve(dirFD, nonNegative(size-st.Size))
		if err != nil {
			return err
		}
		defer res.release()
	}
	if err := unix.Ftruncate(fd, size); err != nil {
		return fmt.Errorf("truncate %q: %w", name, err)
	}
	return nil
}

// Statfs is the answer of /files/statfs: the figures of statvfs(3) for the
// volume that holds the data root.
type Statfs struct {
	BlockSize   uint64 `json:"blockSize"`
	FragSize    uint64 `json:"fragmentSize"`
	Blocks      uint64 `json:"blocks"`
	BlocksFree  uint64 `json:"blocksFree"`
	BlocksAvail uint64 `json:"blocksAvailable"`
	Files       uint64 `json:"files"`
	FilesFree   uint64 `json:"filesFree"`
	NameMax     uint64 `json:"nameMax"`
	ReadOnly    bool   `json:"readOnly"`
	ID          uint64 `json:"id"`
}

// statfs answers GET /files/statfs?path=: the volume figures of the folder
// path (or the folder that holds the file path).
func (h *handler) statfs(w http.ResponseWriter, req *http.Request) {
	comps, err := h.followed(req.URL.Query().Get("path"), true)
	if err != nil {
		h.fail(w, err)
		return
	}
	out, err := h.statfsPath(comps)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, out)
}

func (h *handler) statfsPath(comps []string) (Statfs, error) {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return Statfs{}, err
	}
	defer closeFD(rootFD)
	dirFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		return Statfs{}, err
	}
	defer closeFD(dirFD)
	// The entry's own descriptor: a folder may be the mount point of
	// another volume (a separate mods volume, say).
	fd, _, err := h.openPathEntry(dirFD, parentsOf(comps), name)
	if err != nil {
		return Statfs{}, err
	}
	defer closeFD(fd)
	var s unix.Statfs_t
	if err := unix.Fstatfs(fd, &s); err != nil {
		return Statfs{}, fmt.Errorf("statfs: %w", err)
	}
	return statfsFrom(&s), nil
}

// nonNegative converts a statfs field the kernel never reports negative.
func nonNegative(v int64) uint64 {
	if v < 0 {
		return 0
	}
	return uint64(v)
}

// statfsFrom converts the kernel's statfs figures.
func statfsFrom(s *unix.Statfs_t) Statfs {
	frag := nonNegative(s.Frsize)
	if frag == 0 {
		frag = nonNegative(s.Bsize)
	}
	id := fsidWord(s.Fsid.Val[0])<<32 | fsidWord(s.Fsid.Val[1])
	return Statfs{
		BlockSize:   nonNegative(s.Bsize),
		FragSize:    frag,
		Blocks:      s.Blocks,
		BlocksFree:  s.Bfree,
		BlocksAvail: s.Bavail,
		Files:       s.Files,
		FilesFree:   s.Ffree,
		NameMax:     nonNegative(s.Namelen),
		ReadOnly:    nonNegative(s.Flags)&unix.ST_RDONLY != 0,
		ID:          id,
	}
}

// fsidWord returns the 32 bits of one fsid word as an unsigned value: the
// id is opaque, so a negative word keeps its two's-complement bits.
func fsidWord(v int32) uint64 {
	return nonNegative(int64(v) & 0xffffffff)
}
