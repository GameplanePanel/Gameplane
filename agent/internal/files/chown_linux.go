package files

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"golang.org/x/sys/unix"
)

// chownIDs are the owners /files/chown may set: the game's uid and gid, and
// the agent's own (the owner of everything it writes). Any other owner,
// root included, is refused. A zero value disables chown.
type chownIDs struct {
	enabled bool
	uids    []int
	gids    []int
}

// WithChown enables /files/chown for the game's uid and gid. The agent needs
// the CHOWN capability for it, which the operator grants only together with
// this flag (never under the restricted workload profile). A gameUID that is
// not positive leaves chown disabled: without a known non-root game uid there
// is nothing useful to set, and root is never a target. A gameGID that is
// not positive adds no group.
func WithChown(gameUID, gameGID int) Option {
	return func(h *handler) {
		if gameUID <= 0 {
			return
		}
		h.chown = chownIDs{enabled: true, uids: []int{gameUID, unix.Getuid()}, gids: []int{unix.Getgid()}}
		if gameGID > 0 {
			h.chown.gids = append(h.chown.gids, gameGID)
		}
	}
}

var errChownRefused = errors.New("owner not allowed")

// chownArg parses an optional uid or gid query value; absent means -1 (keep).
func chownArg(v string, allowed []int) (int, error) {
	if v == "" {
		return -1, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: bad id %q", errBadPath, v)
	}
	for _, a := range allowed {
		if n == a {
			return n, nil
		}
	}
	return 0, errChownRefused
}

// chownTarget changes the owner and/or group of one entry, never following
// a symlink, never recursing.
func (h *handler) chownTarget(w http.ResponseWriter, req *http.Request) {
	if !h.chown.enabled {
		http.Error(w, "chown not supported", http.StatusNotImplemented)
		return
	}
	q := req.URL.Query()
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
	gids := h.chown.gids
	if h.hasSharedGroup {
		gids = append(append([]int(nil), gids...), h.sharedGroup)
	}
	uid, err := chownArg(q.Get("uid"), h.chown.uids)
	if err == nil {
		var gid int
		gid, err = chownArg(q.Get("gid"), gids)
		if err == nil {
			err = h.chownPath(comps, uid, gid)
		}
	}
	switch {
	case errors.Is(err, errChownRefused):
		http.Error(w, "owner not allowed", http.StatusForbidden)
	case err != nil:
		h.fail(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (h *handler) chownPath(comps []string, uid, gid int) error {
	if uid < 0 && gid < 0 {
		return nil
	}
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
	if name == "" {
		if err := unix.Fchown(dirFD, uid, gid); err != nil {
			return fmt.Errorf("chown root: %w", err)
		}
		return nil
	}
	h.fire("chown", parentsOf(comps), name)
	if err := unix.Fchownat(dirFD, name, uid, gid, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Errorf("chown %q: %w", name, err)
	}
	return nil
}
