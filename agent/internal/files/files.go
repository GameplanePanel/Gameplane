// Package files serves the file-browser HTTP API. All paths are resolved
// relative to a fixed root (e.g. /data). The requested path is validated
// lexically, then every operation runs relative to a directory descriptor
// opened on that root, one component at a time with symlinks refused (see
// rooted_linux.go), so a filesystem change made after validation cannot
// redirect an operation outside the root.
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"
	"golang.org/x/sys/unix"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// errPathOutOfRoot is the only "bad path" error safe to echo back to the
// client. Anything else (filesystem errors, etc.) might leak absolute paths or
// volume internals — those get logged and 400'd with a generic message.
// Handlers route through fail()/badRequest() so the classification is
// enforced in one place.
var errPathOutOfRoot = errors.New("path escapes root")

// errDotfile rejects any path with a reserved component (follow_linux.go):
// Gameplane's own state, such as the mods manifest, and the temporary files
// of writes in progress. Other dotfiles are ordinary files. The message is
// kept for clients that match it. Like errPathOutOfRoot it is safe to echo.
var errDotfile = errors.New("dotfile access denied")

// errFileExists is a client-safe conflict for create-only operations.
var errFileExists = errors.New("file already exists")

// errNotFile and errNotDir refuse a delete whose type= does not match the entry.
var (
	errNotFile = errors.New("is a directory")
	errNotDir  = errors.New("not a directory")
)

// removeKind limits a non-recursive delete to one kind of entry.
type removeKind int

const (
	removeAny  removeKind = iota // a file, a symlink or an empty directory
	removeFile                   // anything but a directory (type=file)
	removeDir                    // only an empty directory (type=dir)
)

// errNoSpace refuses a stream upload the volume cannot hold.
var errNoSpace = errors.New("not enough free space on the volume")

// errBadRename refuses a rename the kernel rejects as invalid, such as moving
// a directory into itself.
var errBadRename = errors.New("invalid rename")

// errBadOffset refuses a resume offset beyond the existing file's size.
var errBadOffset = errors.New("offset beyond existing file size")

type handler struct {
	policy          *sa.FilePolicy
	shared          *handler
	operation       string
	followLinks     bool
	ctx             context.Context
	reviewRemaining *int // optional bound for a read-only directory inspection
	archiveLock     sync.Mutex
	root            string

	// beforeOpen is a test seam. When non-nil it is called synchronously
	// immediately before a path component is opened ("open"), before the
	// destination of a write is inspected ("stat"), before the final rename of
	// an atomic write ("commit") and before a non-recursive delete ("remove").
	// dir is the slash-joined parent path below the root ("" for the root).
	// Production code never sets it.
	beforeOpen func(stage, dir, name string)
	// Test seam for a filesystem that refuses access-metadata restoration.
	preserveAccess func(*os.File, fileAccess) error
	// Test seam for volumes without rename flags. Kept on the shared handler.
	renameat2 func(int, string, int, string, uint) error

	// maxUploadBytes caps one /files/stream upload (offset prefix included).
	maxUploadBytes int64
	// freeBytes is a test seam for the free-space check of /files/stream;
	// nil uses statfs on the target directory.
	freeBytes func(dirFD int) (uint64, error)

	// reserveMu guards reserved, the bytes that in-flight /files/stream uploads
	// with a known length have claimed on the volume but not yet written.
	reserveMu sync.Mutex
	reserved  uint64

	// sharedGroup is the game's filesystem group (the pod fsGroup); it
	// applies only when hasSharedGroup is set. New files and folders join it
	// with group write so the game container, which runs as another uid, can
	// change what was uploaded.
	sharedGroup    int
	hasSharedGroup bool

	// chown lists the owners /files/chown may set; disabled by default.
	chown chownIDs

	// edits holds the open edit sessions (session_linux.go).
	edits editSessions
}

// DefaultMaxUploadBytes is the /files/stream limit when no option sets one
// (Helm files.maxUploadSize, spec 040 OD-6).
const DefaultMaxUploadBytes int64 = 20 << 30

// Option configures Mount.
type Option func(*handler)

// WithMaxUploadBytes sets the /files/stream size limit; n <= 0 keeps the default.
func WithMaxUploadBytes(n int64) Option {
	return func(h *handler) {
		if n > 0 {
			h.maxUploadBytes = n
		}
	}
}

// WithSharedGroup makes new files and folders join group gid with group
// write (see DetectSharedGroup). A negative gid leaves them 0644 and 0755.
func WithSharedGroup(gid int) Option {
	return func(h *handler) {
		h.sharedGroup, h.hasSharedGroup = gid, gid >= 0
	}
}

// Mount registers the file-browser HTTP handlers on the supplied router.
func Mount(r chi.Router, root string, opts ...Option) {
	h := &handler{root: filepath.Clean(root), maxUploadBytes: DefaultMaxUploadBytes}
	for _, opt := range opts {
		opt(h)
	}
	r.Route("/files", func(r chi.Router) { h.mountFileRoutes(r, false) })
	r.Route("/scoped/files", func(r chi.Router) { h.mountFileRoutes(r, true) })
}

// Entry is one directory item returned by /files/list.
type Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	Dir     bool   `json:"dir"`
	ModTime string `json:"modTime"`
	// UID and GID are the numeric owner and group. SFTP clients read them
	// before chown/chgrp and in "ls -l".
	UID uint32 `json:"uid"`
	GID uint32 `json:"gid"`
}

// resolve validates the client-supplied path lexically (dot components,
// escape from the root) and returns it joined below the root. It does not
// touch the filesystem: symlink and dotfile-through-symlink checks happen
// while the descriptor walk performs the operation, so there is no
// validated-then-reopened window to race.
func (h *handler) resolve(rel string) (string, error) {
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return h.root, nil
	}
	if hasReservedComponent(rel) {
		return "", errDotfile
	}
	// ".." is refused outright rather than clamped at the root, so a request
	// that tries to climb out gets a 400, not a file it did not name.
	if slices.Contains(strings.Split(rel, "/"), "..") {
		return "", errPathOutOfRoot
	}
	abs := filepath.Join(h.root, filepath.Clean("/"+rel))
	if !strings.HasPrefix(abs, h.root+string(os.PathSeparator)) && abs != h.root {
		return "", errPathOutOfRoot
	}
	return abs, nil
}

// components validates rel and returns its path components below the root
// (nil for the root itself).
func (h *handler) components(rel string) ([]string, error) {
	if h.policy != nil {
		p, ok := sa.CanonicalFilePath(rel)
		if !ok {
			return nil, errBadPath
		}
		if p == "." {
			return nil, nil
		}
		if strings.Count(p, "/") >= maxFileDepth {
			return nil, errArchiveLimit
		}
	}
	p, err := h.resolve(rel)
	if err != nil {
		return nil, err
	}
	return relComponents(h.root, p)
}

// badRequest writes a 400 with a client-safe message. errPathOutOfRoot and
// errDotfile are the classes we echo verbatim — everything else (filesystem
// errors, multipart parse details, etc.) is logged and replaced with a
// generic "bad request" so filesystem/implementation details stay inside the
// pod.
func (h *handler) badRequest(w http.ResponseWriter, err error) {
	if errors.Is(err, errPathOutOfRoot) || errors.Is(err, errDotfile) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	slog.Warn("files bad request", "err", err)
	http.Error(w, "bad request", http.StatusBadRequest)
}

// fail maps an error from path validation or a descriptor walk to a response:
// bad-path classes are 400s via badRequest, everything else goes through
// httpErr (404/403/409/413/500).
func (h *handler) fail(w http.ResponseWriter, err error) {
	if errors.Is(err, errPathOutOfRoot) || errors.Is(err, errDotfile) || errors.Is(err, errBadPath) {
		h.badRequest(w, err)
		return
	}
	httpErr(w, err)
}

func (h *handler) list(w http.ResponseWriter, req *http.Request) {
	comps, err := h.followed(req.URL.Query().Get("path"), true)
	if err != nil {
		h.fail(w, err)
		return
	}
	out, err := h.listDir(comps)
	if err != nil {
		h.fail(w, err)
		return
	}
	httpjson.Write(w, http.StatusOK, out)
}

func (h *handler) read(w http.ResponseWriter, req *http.Request) {
	f, fi, ok := h.openRegular(w, req, "is a directory")
	if !ok {
		return
	}
	defer func() { _ = f.Close() }()
	const maxRead = 2 << 20 // 2 MiB inline read
	if fi.Size() > maxRead {
		http.Error(w, "file too large; use /files/download", http.StatusRequestEntityTooLarge)
		return
	}
	http.ServeContent(w, req, fi.Name(), fi.ModTime(), io.NewSectionReader(f, 0, fi.Size()))
}

func (h *handler) download(w http.ResponseWriter, req *http.Request) {
	f, fi, ok := h.openRegular(w, req, "download of directories not supported")
	if !ok {
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename=%q`, fi.Name()))
	http.ServeContent(w, req, fi.Name(), fi.ModTime(), f)
}

// openRegular opens the regular file the request names. When it cannot, it
// answers the request and returns false; dirMessage is the answer for a
// directory. The caller closes the file.
func (h *handler) openRegular(w http.ResponseWriter, req *http.Request, dirMessage string) (*os.File, os.FileInfo, bool) {
	comps, err := h.followed(req.URL.Query().Get("path"), true)
	if err != nil {
		h.fail(w, err)
		return nil, nil, false
	}
	f, err := h.openFile(comps)
	if err != nil {
		h.fail(w, err)
		return nil, nil, false
	}
	fi, err := f.Stat()
	switch {
	case err != nil:
		httpErr(w, err)
	case fi.IsDir():
		http.Error(w, dirMessage, http.StatusBadRequest)
	case !fi.Mode().IsRegular():
		http.Error(w, "not a regular file", http.StatusBadRequest)
	default:
		return f, fi, true
	}
	_ = f.Close()
	return nil, nil, false
}

func (h *handler) mkdir(w http.ResponseWriter, req *http.Request) {
	comps, err := h.followed(req.URL.Query().Get("path"), false)
	if err != nil {
		h.fail(w, err)
		return
	}
	if err := h.makeDirs(comps); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) del(w http.ResponseWriter, req *http.Request) {
	comps, err := h.followed(req.URL.Query().Get("path"), false)
	if err != nil {
		h.fail(w, err)
		return
	}
	if len(comps) == 0 {
		http.Error(w, "refusing to delete root", http.StatusBadRequest)
		return
	}
	// type=file or type=dir makes the delete refuse the other kind in the same
	// system call, so a client that checked the type earlier (SFTP rm and
	// rmdir) cannot remove an entry that was replaced since.
	recursive := req.URL.Query().Get("recursive") == "true"
	var kind removeKind
	switch req.URL.Query().Get("type") {
	case "":
		kind = removeAny
	case "file":
		kind = removeFile
	case "dir":
		kind = removeDir
	default:
		http.Error(w, "type must be file or dir", http.StatusBadRequest)
		return
	}
	if recursive && kind != removeAny {
		http.Error(w, "type cannot be combined with recursive", http.StatusBadRequest)
		return
	}
	// A recursive delete refuses trees containing reserved entries, since a
	// direct request for such a path is denied too. A symlink is deleted as the
	// link it is, never dereferenced.
	if err := h.removePath(comps, recursive, kind); err != nil {
		h.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// httpErr maps storage errors to safe HTTP responses, including wrapped body
// limits as 413. Internal error details are logged rather than returned.
func httpErr(w http.ResponseWriter, err error) {
	var tooLarge *http.MaxBytesError
	var denied *deniedError
	switch {
	case errors.As(err, &tooLarge):
		http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
	case errors.Is(err, errArchiveLimit):
		http.Error(w, errArchiveLimit.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, errFileExists):
		http.Error(w, errFileExists.Error(), http.StatusConflict)
	case errors.Is(err, errNotFile) || errors.Is(err, errNotDir):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, errPreserveAccess):
		http.Error(w, "cannot preserve existing file access; the file changed or the filesystem does not support its group/POSIX ACL permissions", http.StatusConflict)
	case errors.Is(err, errNoSpace) || errors.Is(err, unix.ENOSPC):
		http.Error(w, errNoSpace.Error(), http.StatusInsufficientStorage)
	case errors.Is(err, errBadOffset):
		http.Error(w, errBadOffset.Error(), http.StatusRequestedRangeNotSatisfiable)
	case errors.Is(err, errBadRename):
		http.Error(w, errBadRename.Error(), http.StatusBadRequest)
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.As(err, &denied):
		// The path is relative to the data root, as the client sent it.
		http.Error(w, denied.Error(), http.StatusForbidden)
	case errors.Is(err, os.ErrPermission):
		http.Error(w, "forbidden", http.StatusForbidden)
	default:
		// Never echo the raw error — it frequently contains absolute
		// paths, syscall details, or PVC mount info.
		slog.Warn("files internal error", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

// dirMode is the permission for directories the agent creates (mkdir, upload
// and write ancestors). The game container runs as a different uid and, on
// templates without an fsGroup, reaches the data volume only through the
// "other" bits, so directories must be traversable (0o755) just like files are
// readable (0o644). The gosec G301 finding for this file is scoped in
// .golangci.yml.
const dirMode = 0o755
