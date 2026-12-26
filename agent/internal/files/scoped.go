package files

import (
	"encoding/json"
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

const maxFileDepth = sa.MaxFileDepth

// Both mounts share the operations and timeouts. The separate scoped route
// fails closed on older agents that would ignore an unfamiliar header.
func (h *handler) mountFileRoutes(r chi.Router, scoped bool) {
	mount := func(r chi.Router, method, name string, op fileOperation) {
		r.MethodFunc(method, "/"+name, func(w http.ResponseWriter, req *http.Request) {
			active := h
			if scoped {
				active = h.forRequest(req, name)
				if active == nil {
					http.Error(w, "forbidden", http.StatusForbidden)
					return
				}
			}
			op(active, w, req)
		})
	}
	mount(r, "GET", "download", (*handler).download)
	mount(r, "GET", "archive", (*handler).archive)
	mount(r, "POST", "archive", (*handler).archive)
	mount(r, "POST", "upload", (*handler).upload)
	mount(r, "PUT", "stream", (*handler).stream)
	mount(r, "PUT", "editwrite", (*handler).editWrite)
	mount(r, "POST", "editopen", (*handler).editOpen)
	mount(r, "POST", "editcommit", endEdit(true))
	mount(r, "DELETE", "editabort", endEdit(false))
	r.Group(func(b chi.Router) {
		b.Use(middleware.Timeout(30 * time.Second))
		if scoped {
			b.Get("/ready", scopedFilesReady)
			mount(b, "GET", "review", (*handler).reviewTree)
		}
		mount(b, "POST", "write", (*handler).write)
		mount(b, "GET", "list", (*handler).list)
		mount(b, "GET", "stat", (*handler).stat)
		mount(b, "GET", "read", (*handler).read)
		mount(b, "POST", "create", (*handler).create)
		mount(b, "POST", "mkdir", (*handler).mkdir)
		mount(b, "POST", "rename", (*handler).rename)
		mount(b, "DELETE", "delete", (*handler).del)
		mount(b, "POST", "chown", (*handler).chownTarget)
		mount(b, "POST", "setattr", (*handler).setattr)
		mount(b, "GET", "statfs", (*handler).statfs)
		mount(b, "POST", "symlink", (*handler).symlink)
		mount(b, "POST", "link", (*handler).link)
		mount(b, "GET", "readlink", (*handler).readlink)
		mount(b, "GET", "editread", (*handler).editRead)
		mount(b, "GET", "editstat", (*handler).editStat)
		mount(b, "POST", "edittruncate", (*handler).editTruncate)
		mount(b, "POST", "editsync", (*handler).editSync)
	})
}

// scopedFilesReady confirms the UID-guarded agent supports scoped file
// operations without opening any entry, including the data root.
func scopedFilesReady(w http.ResponseWriter, req *http.Request) {
	uid := chi.URLParam(req, "uid")
	expected, err := (sa.FilePolicy{UID: uid, Allow: map[string][]sa.Selector{}}).Encode()
	policies := req.Header.Values(sa.FilePolicyHeader)
	if err != nil || len(policies) != 1 || policies[0] != expected || req.URL.RawQuery != "" || req.ContentLength != 0 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]string{"uid": uid})
}

func endEdit(commit bool) fileOperation {
	return func(h *handler, w http.ResponseWriter, r *http.Request) {
		h.editEnd(commit)(w, r)
	}
}

func (h *handler) forRequest(req *http.Request, op string) *handler {
	headers := req.Header.Values(sa.FilePolicyHeader)
	if len(headers) != 1 {
		return nil
	}
	policy, err := sa.DecodeFilePolicy(headers[0])
	if err != nil || policy.UID != chi.URLParam(req, "uid") {
		return nil
	}
	if op == "archive" {
		op = "archiveDownload"
		if req.Method == http.MethodPost {
			op = "archiveCreate"
		}
	}
	q, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil || !policy.AllowsFileRequest(op, q) {
		return nil
	}
	return &handler{
		root: h.root, maxUploadBytes: h.maxUploadBytes, shared: h, chown: h.chown,
		hasSharedGroup: h.hasSharedGroup, sharedGroup: h.sharedGroup,
		policy: &policy, operation: op, ctx: req.Context(),
		followLinks: canFollowLinks(policy, op, q.Get("intent")),
	}
}

// Resolving even an intermediate link can probe a hidden sibling. Retain
// the descriptor-only O_NOFOLLOW walk unless every possible effect of this
// operation covers every name, including the target of an unexpected link.
func canFollowLinks(p sa.FilePolicy, op, intent string) bool {
	if op == "stat" && intent != "" {
		switch intent {
		case "read":
			op = "download"
		case "write":
			op = "stream"
		default:
			op = intent
		}
	}
	switch op {
	case "stat", "list", "read":
		return p.AllowsVolume(op)
	case "download":
		return p.AllowsVolume("download", "read")
	case "create":
		return p.AllowsVolume("create", "mkdir", "list")
	case "write":
		return p.AllowsVolume("write", "read", "create", "mkdir", "list")
	case "upload", "stream":
		return p.AllowsVolume("upload", "write", "read", "download", "create", "mkdir", "list")
	case "mkdir":
		return p.AllowsVolume("mkdir", "list")
	case "rename":
		return p.AllowsVolume("rename", "delete", "write", "read", "create", "mkdir", "list")
	case "delete":
		return p.AllowsVolume("delete", "read", "list")
	case "editopen", "editwrite", "editread", "editstat", "editsync", "edittruncate", "editcommit", "editabort":
		return p.AllowsVolume("upload", "write", "read", "download", "create", "list")
	case "chown", "setattr", "link", "symlink", "statfs", "readlink":
		// AllowsFileRequest already requires volume-wide access.
		return true
	default:
		return false
	}
}

// A hard link does not traverse a symlink. Its other names cannot be
// enumerated from the descriptor, so a partial grant cannot safely expose
// the inode, including through an archive or the kept prefix of an upload.
func (h *handler) allowsInode(st *unix.Stat_t) bool {
	if h.policy == nil || st.Nlink < 2 || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return true
	}
	switch h.operation {
	case "archiveCreate":
		return h.policy.AllowsVolume("archiveCreate", "read")
	case "archiveDownload":
		return h.policy.AllowsVolume("archiveDownload", "read", "download")
	case "review":
		return h.policy.AllowsVolume("delete", "read", "list")
	default:
		return h.followLinks
	}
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
	// A shallow source can become too deep when moved under a new parent.
	if h.policy != nil && (len(parents) >= maxFileDepth || strings.Count(dest, "/") >= maxFileDepth) {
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
	if !h.allowsInode(&st) || !h.allowed(source, "read") || dest != "" && !h.allowed(dest, "create", "list") {
		return removeAny, os.ErrPermission
	}
	return removeFile, nil
}

// entryEffects checks the source removal plus, for a move, its resulting
// destination. It traverses O_NOFOLLOW directory descriptors only.
func (h *handler) entryEffects(fd int, parents []string, name, dest string) error {
	if h.policy == nil {
		return nil
	}
	kind, err := h.removalType(fd, parents, name, dest)
	if err != nil || kind != removeDir {
		return err
	}
	child, err := h.openChild(fd, parents, name, dirFlags)
	if err != nil {
		return err
	}
	defer closeFD(child)
	childParents := append(slices.Clone(parents), name)
	return visitNames(child, func(n string) error {
		if reservedName(n) || !sa.ValidFilePath(n) {
			return os.ErrPermission
		}
		moved := ""
		if dest != "" {
			moved = path.Join(dest, n)
		}
		return h.entryEffects(child, childParents, n, moved)
	})
}
