package files

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"golang.org/x/sys/unix"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
)

// stat returns the Entry for one path (spec 040 T005). A symlink at the final
// component is reported as itself (lstat), like /files/list; it is never followed.
func (h *handler) stat(w http.ResponseWriter, req *http.Request) {
	comps, err := h.components(req.URL.Query().Get("path"))
	if err != nil {
		h.fail(w, err)
		return
	}
	e, err := h.statEntry(comps)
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
	}, nil
}
