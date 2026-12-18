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
	if err != nil {
		h.fail(w, err)
		return
	}
	if follow && strings.HasPrefix(e.Mode, "L") {
		// A dangling link: its target does not exist inside the root, so a
		// stat that follows it finds nothing, as stat(2) answers ENOENT.
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	httpjson.Write(w, http.StatusOK, e)
}

// followedTarget resolves raw like followed with the last link followed, and
// refuses a dangling last link with os.ErrNotExist: an operation that acts on
// a link's target (chown, setstat) must not change the link itself when its
// target is missing, as chown(2) and utimensat(2) answer ENOENT.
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
		return nil, fmt.Errorf("%w: dangling link", os.ErrNotExist)
	}
	return comps, nil
}

func (h *handler) statEntry(comps []string) (Entry, error) {
	rootFD, err := openRoot(h.root)
	if err != nil {
		return Entry{}, err
	}
	defer closeFD(rootFD)
	dirFD, name, err := h.locate(rootFD, comps)
	if err != nil {
		return Entry{}, err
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
		return Entry{}, fmt.Errorf("stat %q: %w", name, err)
	}
	mode := fileModeFromStat(st.Mode)
	path := "/"
	if name != "" {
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
