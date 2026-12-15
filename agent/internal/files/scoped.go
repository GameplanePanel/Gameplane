package files

import (
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"golang.org/x/sys/unix"
)

type fileOperation func(*handler, http.ResponseWriter, *http.Request)

// mountScoped uses a distinct wire route so an older agent cannot silently
// ignore a policy header. UID guard and mTLS precede these handlers.
func (h *handler) mountScoped(r chi.Router) {
	r.Route("/scoped/files", func(r chi.Router) {
		mount := func(r chi.Router, method, name string, op fileOperation) {
			r.MethodFunc(method, "/"+name, func(w http.ResponseWriter, req *http.Request) {
				policy, err := sa.DecodeFilePolicy(req.Header.Get(sa.FilePolicyHeader))
				if err != nil || len(req.Header.Values(sa.FilePolicyHeader)) != 1 || policy.UID != chi.URLParam(req, "uid") {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				scoped := &handler{root: h.root, maxUploadBytes: h.maxUploadBytes, policy: &policy, shared: h, operation: name, ctx: req.Context()}
				q, err := url.ParseQuery(req.URL.RawQuery)
				if err != nil || !scoped.allowQuery(method, q) {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
				op(scoped, w, req)
			})
		}
		mount(r, "GET", "download", (*handler).download)
		mount(r, "GET", "archive", (*handler).archive)
		mount(r, "POST", "archive", (*handler).archive)
		mount(r, "POST", "upload", (*handler).upload)
		mount(r, "PUT", "stream", (*handler).stream)
		r.Group(func(b chi.Router) {
			b.Use(middleware.Timeout(30 * time.Second))
			mount(b, "POST", "write", (*handler).write)
			mount(b, "GET", "list", (*handler).list)
			mount(b, "GET", "review", (*handler).reviewTree)
			mount(b, "GET", "stat", (*handler).stat)
			mount(b, "GET", "read", (*handler).read)
			mount(b, "POST", "create", (*handler).create)
			mount(b, "POST", "mkdir", (*handler).mkdir)
			mount(b, "POST", "rename", (*handler).rename)
			mount(b, "DELETE", "delete", (*handler).del)
		})
	})
}

func (h *handler) allowQuery(method string, q url.Values) bool {
	if h.operation == "rename" {
		return h.policy.Reachable("files.rename", ".")
	}
	raw := q["path"]
	if len(raw) == 0 {
		raw = []string{""}
	}
	if h.operation != "archive" && len(raw) != 1 {
		return false
	}
	if h.operation == "archive" {
		h.operation = "archiveDownload"
		if method == "POST" {
			h.operation = "archiveCreate"
			dest, ok := sa.CanonicalFilePath(q.Get("dest"))
			if !ok || !h.allowed(dest, "create", "list") || len(q["dest"]) != 1 {
				return false
			}
		}
	}
	for _, v := range raw {
		p, ok := sa.CanonicalFilePath(v)
		if !ok {
			return false
		}
		if intent := q.Get("intent"); intent != "" {
			return h.operation == "stat" && h.policy.CanProbe(intent, p)
		}
		switch h.operation {
		case "review":
			if !h.allowed(p, "list") {
				return false
			}
		case "list", "upload":
			if !h.policy.Reachable("files."+h.operation, p) {
				return false
			}
		case "stream":
			if !h.policy.CanProbe("write", p) {
				return false
			}
		case "write":
			if !h.allowed(p, "create", "list") && !h.allowed(p, "write", "read") {
				return false
			}
		case "mkdir", "create":
			if !h.allowed(p, h.operation, "list") {
				return false
			}
		case "download":
			if !h.allowed(p, "download", "read") {
				return false
			}
		default:
			if !h.allowed(p, h.operation) {
				return false
			}
		}
	}
	return true
}

func (h *handler) volume() *handler {
	if h.shared != nil {
		return h.shared
	}
	return h
}

func (h *handler) allowed(p string, actions ...string) bool {
	if h.policy == nil {
		return true
	}
	if h.ctx.Err() != nil {
		return false
	}
	for _, id := range actions {
		if !h.policy.Allows("files."+id, p) {
			return false
		}
	}
	return true
}
func relative(comps []string) string {
	if len(comps) == 0 {
		return "."
	}
	return strings.Join(comps, "/")
}

// removalType returns the kind authorized by the view check. The removal
// syscall must refuse the other kind even if an entry changes after this probe.
func (h *handler) removalType(fd int, parents []string, name, dest string) (removeKind, error) {
	if h.policy != nil && len(parents) >= 128 {
		return removeAny, errArchiveLimit
	}
	if h.reviewRemaining != nil {
		if *h.reviewRemaining <= 0 {
			return removeAny, errArchiveLimit
		}
		*h.reviewRemaining--
	}
	source := strings.TrimPrefix(entryPath(parents, name), "/")
	if !h.allowed(source, "delete") || dest != "" && (!h.allowed(source, "rename") || !h.allowed(dest, "rename")) {
		return removeAny, os.ErrPermission
	}
	var st unix.Stat_t
	if err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return removeAny, err
	}
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		if !h.allowed(source, "list") || dest != "" && !h.allowed(dest, "mkdir", "list") {
			return removeAny, os.ErrPermission
		}
		return removeDir, nil
	}
	if !h.allowed(source, "read") || dest != "" && !h.allowed(dest, "create", "list") {
		return removeAny, os.ErrPermission
	}
	return removeFile, nil
}

// entryEffects checks the source removal plus, for a move, its resulting
// destination. It traverses O_NOFOLLOW directory descriptors only.
func (h *handler) entryEffects(fd int, parents []string, name, dest string, descend bool) error {
	if h.policy == nil {
		return nil
	}
	kind, err := h.removalType(fd, parents, name, dest)
	if err != nil || kind != removeDir || !descend {
		return err
	}
	child, err := h.openChild(fd, parents, name, dirFlags)
	if err != nil {
		return err
	}
	defer closeFD(child)
	limit := -1
	if h.reviewRemaining != nil {
		limit = *h.reviewRemaining + 1
	}
	names, err := dirNamesLimit(child, limit)
	if err != nil {
		return err
	}
	childParents := append(slices.Clone(parents), name)
	for _, n := range names {
		if strings.HasPrefix(n, ".") || !sa.ValidFilePath(n) {
			return os.ErrPermission
		}
		moved := ""
		if dest != "" {
			moved = path.Join(dest, n)
		}
		if err := h.entryEffects(child, childParents, n, moved, true); err != nil {
			return err
		}
	}
	return nil
}
