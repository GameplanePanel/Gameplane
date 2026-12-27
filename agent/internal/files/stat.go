package files

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
)

// stat returns the Entry for one path (spec 040 T005). A symlink at the final
// component is reported as itself (lstat), like /files/list, unless
// follow=true asks for its target (resolved inside the data root).
func (h *handler) stat(w http.ResponseWriter, req *http.Request) {
	// follow=true answers for a link's target (SFTP stat); without it the
	// link itself (lstat).
	follow := req.URL.Query().Get("follow") == "true"
	comps, err := h.followed(req.URL.Query().Get("path"), follow)
	if err != nil {
		h.fail(w, err)
		return
	}
	e, err := h.statEntry(comps)
	if err == nil && follow && strings.HasPrefix(e.Mode, "L") {
		if h.policy != nil && !h.followLinks {
			h.fail(w, os.ErrPermission)
			return
		}
		// A dangling or unauthorized link must not supply a successful
		// SFTP open probe or metadata for a followed entry.
		err = os.ErrNotExist
	}
	if h.policy != nil && req.URL.Query().Get("intent") != "" {
		name := relative(comps)
		intent := req.URL.Query().Get("intent")
		if intent == "write" && (errors.Is(err, os.ErrNotExist) && !h.allowed(name, "create", "list") || err == nil && !h.allowed(name, "write", "read")) {
			h.fail(w, os.ErrPermission)
			return
		}
		if intent == "delete" && err == nil && (e.Dir && !h.allowed(name, "list") || !e.Dir && !h.allowed(name, "read")) {
			h.fail(w, os.ErrPermission)
			return
		}
		if err != nil {
			h.fail(w, err)
			return
		}
		projected := map[string]any{"dir": e.Dir}
		if intent == "read" {
			projected["size"] = e.Size
		}
		httpjson.Write(w, http.StatusOK, projected)
		return
	}
	if err != nil {
		h.fail(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, e)
}

// followedTarget resolves raw like followed with the last link followed, and
// refuses a dangling last link with errLinkTraversal (400, like a read or
// write through it): an operation that acts on a link's target (chown,
// setstat) must never change the link itself when its target is missing.
func (h *handler) followedTarget(raw string) ([]string, error) {
	comps, err := h.followed(raw, true)
	if err != nil || len(comps) == 0 {
		return comps, err
	}
	e, err := h.statEntry(comps)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return comps, nil
		}
		return nil, err
	}
	if strings.HasPrefix(e.Mode, "L") {
		return nil, errLinkTraversal
	}
	return comps, nil
}

func (h *handler) statInfo(comps []string) (unix.Stat_t, error) {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return unix.Stat_t{}, err
	}
	defer closeFD(rootFD)
	dirFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		return unix.Stat_t{}, err
	}
	defer closeFD(dirFD)
	var st unix.Stat_t
	if name == "" {
		err = unix.Fstat(dirFD, &st)
	} else {
		h.fire("stat", parentsOf(comps), name)
		err = unix.Fstatat(dirFD, name, &st, unix.AT_SYMLINK_NOFOLLOW)
	}
	if err != nil {
		return unix.Stat_t{}, fmt.Errorf("stat %q: %w", name, err)
	}
	return st, nil
}

func (h *handler) statEntry(comps []string) (Entry, error) {
	st, err := h.statInfo(comps)
	if err != nil {
		return Entry{}, err
	}
	if !h.allowsInode(&st) {
		return Entry{}, os.ErrPermission
	}
	mode := fileModeFromStat(st.Mode)
	path, name := "/", ""
	if len(comps) > 0 {
		name = comps[len(comps)-1]
		path = entryPath(comps[:len(comps)-1], name)
	}
	return Entry{
		Name:    name,
		Path:    path,
		Size:    st.Size,
		Mode:    mode.String(),
		Dir:     mode.IsDir(),
		ModTime: time.Unix(st.Mtim.Unix()).UTC().Format(time.RFC3339),
		UID:     st.Uid,
		GID:     st.Gid,
	}, nil
}
