package files

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	"golang.org/x/sys/unix"
)

// maxLinkTarget caps a symbolic link's target, like PATH_MAX.
const maxLinkTarget = 4096

// symlink creates a symbolic link: POST /files/symlink?path=&target=. The
// target must be relative and stay inside the data root when read as a plain
// path from the link's real folder: the game and other containers follow
// links without the agent's in-root resolution, so a link that only the
// agent would keep inside the root is refused. An existing entry at path is
// 409.
func (h *handler) symlink(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	comps, err := h.followed(q.Get("path"), false)
	if err != nil {
		h.fail(w, err)
		return
	}
	target := q.Get("target")
	if target == "" || len(target) > maxLinkTarget || strings.ContainsRune(target, 0) {
		http.Error(w, "invalid link target", http.StatusBadRequest)
		return
	}
	if len(comps) == 0 {
		h.fail(w, errFileExists)
		return
	}
	if err := targetInRoot(len(comps)-1, target); err != nil {
		h.fail(w, err)
		return
	}
	err = h.inParent(comps, func(dirFD int, name string) error {
		if err := unix.Symlinkat(target, dirFD, name); err != nil {
			if errors.Is(err, unix.EEXIST) {
				return errFileExists
			}
			return fmt.Errorf("symlink %q: %w", name, err)
		}
		return nil
	})
	if err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// link creates a hard link at path to the existing file target: POST
// /files/link?path=&target=. Neither end may be a folder (the kernel refuses
// it) and neither may leave the root.
func (h *handler) link(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	comps, err := h.followed(q.Get("path"), false)
	if err != nil {
		h.fail(w, err)
		return
	}
	src, err := h.followed(q.Get("target"), false)
	if err != nil {
		h.fail(w, err)
		return
	}
	if len(comps) == 0 || len(src) == 0 {
		h.fail(w, errFileExists)
		return
	}
	rootFD, err := openRoot(h.root)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer closeFD(rootFD)
	srcDir, srcName, err := h.locate(rootFD, src)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer closeFD(srcDir)
	dstDir, dstName, err := h.locate(rootFD, comps)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer closeFD(dstDir)
	h.fire("link", parentsOf(comps), dstName)
	if err := unix.Linkat(srcDir, srcName, dstDir, dstName, 0); err != nil {
		switch {
		case errors.Is(err, unix.EEXIST):
			h.fail(w, errFileExists)
		case errors.Is(err, unix.EPERM) && isDirAt(srcDir, srcName):
			// Linux answers EPERM for a hard link to a folder.
			h.fail(w, errNotFile)
		case errors.Is(err, unix.EPERM):
			// fs.protected_hardlinks: the agent may not link a file it
			// does not own and cannot write.
			h.fail(w, fmt.Errorf("link %q: %w", dstName, os.ErrPermission))
		default:
			h.fail(w, fmt.Errorf("link %q: %w", dstName, err))
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// readlink answers the target of a symbolic link: GET /files/readlink?path=
// -> {"target"}. Anything else at path is 409 "not a link".
func (h *handler) readlink(w http.ResponseWriter, req *http.Request) {
	comps, err := h.followed(req.URL.Query().Get("path"), false)
	if err != nil {
		h.fail(w, err)
		return
	}
	if len(comps) == 0 {
		http.Error(w, "not a link", http.StatusConflict)
		return
	}
	var target string
	err = h.inParent(comps, func(dirFD int, name string) error {
		buf := make([]byte, maxLinkTarget)
		n, err := unix.Readlinkat(dirFD, name, buf)
		if errors.Is(err, unix.EINVAL) {
			return errNotLink
		}
		if err != nil {
			return fmt.Errorf("readlink %q: %w", name, err)
		}
		target = string(buf[:n])
		return nil
	})
	switch {
	case errors.Is(err, errNotLink):
		http.Error(w, "not a link", http.StatusConflict)
	case err != nil:
		h.fail(w, err)
	default:
		httpjson.Write(w, http.StatusOK, map[string]string{"target": target})
	}
}

var errNotLink = errors.New("not a link")

// inParent opens the folder that holds the last component of comps and runs
// fn on it with that name.
func (h *handler) inParent(comps []string, fn func(dirFD int, name string) error) error {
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
	h.fire("link", parentsOf(comps), name)
	return fn(dirFD, name)
}

// targetInRoot checks a new link's target, read from a folder depth levels
// below the root: it must be relative, never climb above the root and never
// name a reserved entry.
func targetInRoot(depth int, target string) error {
	if strings.HasPrefix(target, "/") {
		return fmt.Errorf("%w (absolute link target)", errPathOutOfRoot)
	}
	// ".." may only lead the target: after a name it would climb back out of
	// a folder that may itself be a link, which a lexical count can't see.
	named := false
	for _, c := range strings.Split(target, "/") {
		switch {
		case c == "" || c == ".":
		case c == "..":
			depth--
			if named || depth < 0 {
				return fmt.Errorf("%w (link target)", errPathOutOfRoot)
			}
		case reservedName(c):
			return errDotfile
		default:
			named = true
			depth++
		}
	}
	return nil
}
