// Package mods serves the mod/plugin management API. Mods are files
// under a directory on the game's data volume (declared by the module's
// spec.capabilities.mods). The dashboard is generic: it lists, installs,
// and removes mods by calling these endpoints; the per-game specifics
// (directory, allowed download hosts) live in the template.
//
// Install downloads a user-supplied URL into the mods directory. Because
// the agent runs in-cluster, that download is a classic SSRF risk, so it
// is guarded three ways: the host must be on the module's allowlist, the
// dialed IP must be public (blocks DNS-rebinding to cluster/metadata
// addresses), and the body is size-capped.
package mods

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/agent/internal/caps"
	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
)

const (
	defaultMaxBytes = 256 << 20 // 256 MiB
	// moduleFileMode is the file permission for extracted mod files. Must be
	// 0o644 (owner rw, group+world r) because the mods volume is shared with
	// the game container, which runs as a different uid and must read the files.
	// The gosec G302 finding for this file is scoped in .golangci.yml.
	moduleFileMode = 0o644
	// moduleDirMode is the permission for directories the agent creates on the
	// shared mods/data volume (mods dir, archive extraction dirs). The game
	// container runs as a different uid and must be able to traverse them.
	// The gosec G301 finding for this file is scoped in .golangci.yml.
	moduleDirMode = 0o755
)

type handler struct {
	dataRoot  string   // trusted root for every file and ledger operation
	dir       string   // absolute mods directory, "" when unconfigured
	exts      []string // lowercased extension allowlist ("" = any)
	allowed   []string // download host allowlist; nil disables installs
	extract   bool     // unpack downloaded archives into per-mod folders
	maxBytes  int64
	client    *http.Client
	mu        sync.Mutex // serializes manifest read-modify-write cycles
	mutations sync.Mutex // Serialize content intents with the manifest that identifies a replacement.
}

// Mod is one installed mod file. Meta is nil for unmanaged files (placed
// out-of-band or installed before the manifest existed).
type Mod struct {
	Name    string   `json:"name"`
	Size    int64    `json:"size"`
	ModTime string   `json:"modTime"`
	Meta    *ModMeta `json:"meta,omitempty"`
}

// Mount registers the mods endpoints. spec is the module's declared mods
// config (nil when the template declares none — every endpoint then
// degrades rather than 404ing, so the dashboard renders uniformly).
func Mount(r chi.Router, dataRoot string, spec *caps.Mods) {
	newHandler(dataRoot, spec).mount(r)
}

// Routes shares the mutation lock and manifest across the legacy and
// UID-bound mounts for a single data volume.
func Routes(dataRoot string, spec *caps.Mods) func(chi.Router) {
	return newHandler(dataRoot, spec).mount
}

func (h *handler) mount(r chi.Router) {
	r = r.With(h.refuseLinkedDir)
	r.Get("/mods", h.list)
	r.Post("/mods/install", func(w http.ResponseWriter, req *http.Request) { h.install(w, req, false) })
	r.Post("/mods/upload", h.upload)
	r.Delete("/mods", h.remove)
	const scoped = "/scoped/content/v1/mods"
	r.Get(scoped, h.list)
	r.Delete(scoped, h.remove)
	for _, base := range []string{"/scoped/mods", scoped} {
		r.Post(base+"/install", func(w http.ResponseWriter, req *http.Request) { h.install(w, req, true) })
		r.Post(base+"/upload", func(w http.ResponseWriter, req *http.Request) { h.storeUpload(w, req, true) })
	}
}

func newHandler(dataRoot string, spec *caps.Mods) *handler {
	h := &handler{}
	if spec == nil || spec.Path == "" {
		return h
	}
	// Resolve the mods dir under the data root, rejecting traversal. The
	// CRD already forbids ".." at apply time; this is defense in depth in
	// case a bundle reaches the agent another way.
	root := filepath.Clean(dataRoot)
	dir := filepath.Join(root, filepath.Clean(spec.Path))
	if dir != root && !strings.HasPrefix(dir, root+string(os.PathSeparator)) {
		slog.Warn("mods path escapes data root; mods disabled", "path", spec.Path)
		return h
	}
	h.dir = dir
	h.dataRoot = root
	h.extract = spec.Extract
	for _, e := range spec.Extensions {
		h.exts = append(h.exts, strings.ToLower(e))
	}
	if spec.Install != nil && len(spec.Install.AllowedHosts) > 0 {
		h.allowed = spec.Install.AllowedHosts
		h.maxBytes = int64(spec.Install.MaxSizeMB) << 20
		if h.maxBytes <= 0 {
			h.maxBytes = defaultMaxBytes
		}
		h.client = newSafeClient(h.allowed)
	}
	return h
}

func (h *handler) list(w http.ResponseWriter, _ *http.Request) {
	if h.dir == "" {
		httpjson.Write(w, http.StatusOK, []Mod{})
		return
	}
	root, err := h.openModsRoot()
	if errors.Is(err, os.ErrNotExist) {
		httpjson.Write(w, http.StatusOK, []Mod{})
		return
	}
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, "mod directory is unavailable")
		return
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "could not read mods directory")
		return
	}
	meta := manifestAt(root).Mods
	out := []Mod{}
	for _, e := range entries {
		name := e.Name()
		info, err := root.Lstat(name)
		if err != nil || !h.listed(name, info) {
			continue
		}
		size := info.Size()
		if h.extract {
			child, err := openModDirectory(root, name)
			if err != nil {
				continue
			}
			size = contentSize(child.FS())
			_ = child.Close()
		}
		out = append(out, Mod{Name: name, Size: size, ModTime: info.ModTime().UTC().Format(time.RFC3339), Meta: meta[name]})
	}
	httpjson.Write(w, http.StatusOK, out)
}

func (p modPublication) installTemp(ctx context.Context, tmp *modTemp, extract bool, maxBytes int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tmp.file.Sync(); err != nil {
		return fmt.Errorf("sync mod: %w", err)
	}
	if extract {
		return p.installArchive(ctx, tmp.file, maxBytes)
	}
	// Change permissions on our file descriptor. Chmod by temporary name
	// could follow a replacement link on the shared volume.
	if err := tmp.file.Chmod(moduleFileMode); err != nil {
		return fmt.Errorf("chmod temp: %w", err)
	}
	err := tmp.file.Close()
	tmp.file = nil
	if err != nil {
		return err
	}
	return p.publish(ctx, tmp.name, tmp.info)
}

func (p modPublication) installArchive(ctx context.Context, zf *os.File, maxBytes int64) error {
	if err := validateComponent(p.name); err != nil {
		return fmt.Errorf("invalid folder name: %w", err)
	}
	info, err := zf.Stat()
	if err != nil {
		return fmt.Errorf("stat archive: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: not a regular file", errBadArchive)
	}
	zr, err := zip.NewReader(zf, info.Size())
	if err != nil {
		return fmt.Errorf("%w: %w", errBadArchive, err)
	}
	root := p.root
	staging := ".ex-" + rand.Text()
	if err := root.Mkdir(staging, 0o700); err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	staged, err := root.Lstat(staging)
	if err != nil || !staged.IsDir() {
		return ErrEscapesRoot
	}
	defer discardEntry(root, staging, staged)
	if err := fillStaging(ctx, root, staging, zr, maxBytes); err != nil {
		return err
	}
	return p.publish(ctx, staging, staged)
}

func fillStaging(ctx context.Context, root *os.Root, staging string, zr *zip.Reader, maxBytes int64) error {
	dst, err := openModDirectory(root, staging)
	if err != nil {
		return fmt.Errorf("open staging dir: %w", err)
	}
	defer func() { _ = dst.Close() }()
	if err := extractArchive(ctx, zr, dst, maxBytes); err != nil {
		return err
	}
	if err := dst.Chmod(".", moduleDirMode); err != nil {
		return fmt.Errorf("chmod archive root: %w", err)
	}
	return nil
}

// Unix mode type bits as stored in a zip entry's external attributes
// (S_IFMT and S_IFLNK). archive/zip keeps its own unexported copies.
const (
	unixTypeMask    = 0o170000
	unixTypeSymlink = 0o120000
)

// maxArchiveEntries caps the entries one archive may hold, so an archive of
// millions of empty files can't exhaust the shared volume's inodes.
const maxArchiveEntries = 10000

// extractArchive writes every entry of zr beneath root. All file system access
// goes through root, so a symlink planted in the tree mid-extraction can't
// redirect a write outside it.
func extractArchive(ctx context.Context, zr *zip.Reader, root *os.Root, maxBytes int64) error {
	if len(zr.File) > maxArchiveEntries {
		return fmt.Errorf("%w: more than %d entries", errTooLarge, maxArchiveEntries)
	}
	var total int64
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Every entry must name a path inside the destination. An entry that
		// would escape fails the whole archive instead of being skipped.
		relative := strings.ReplaceAll(f.Name, "\\", "/")
		name := filepath.Clean(filepath.FromSlash(relative))
		if !filepath.IsLocal(name) || strings.Contains("/"+relative+"/", "/../") || strings.HasPrefix(relative, "/") {
			return fmt.Errorf("zip-slip: %w", ErrEscapesRoot)
		}
		// Reject symlink entries outright: a symlink's target is resolved at use
		// time and therefore cannot be confined by a path check at extraction time.
		//
		// Test the raw Unix type bits as well as Mode(). archive/zip decodes them
		// only when the entry declares a Unix creator (FileHeader.Mode falls back
		// to the MS-DOS attribute bits otherwise, which carry no symlink type), and
		// the archive is untrusted input — a crafted entry can set the symlink type
		// in ExternalAttrs while leaving CreatorVersion zero.
		if f.Mode()&os.ModeSymlink != 0 || (f.ExternalAttrs>>16)&unixTypeMask == unixTypeSymlink {
			return fmt.Errorf("zip-slip: %w", errSymlinkEntry)
		}
		if f.FileInfo().IsDir() {
			if err := root.MkdirAll(name, moduleDirMode); err != nil {
				return fmt.Errorf("create %s: %w", name, err)
			}
			continue
		}
		if dir := filepath.Dir(name); dir != "." {
			if err := root.MkdirAll(dir, moduleDirMode); err != nil {
				return fmt.Errorf("create %s: %w", dir, err)
			}
		}
		n, err := extractEntry(ctx, f, root, name, maxBytes-total+1)
		if err != nil {
			return err
		}
		total += n
		if total > maxBytes {
			return errTooLarge
		}
	}
	return nil
}

// extractEntry copies at most limit bytes of f to name beneath root.
func extractEntry(ctx context.Context, f *zip.File, root *os.Root, name string, limit int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, fmt.Errorf("open entry %s: %w", name, err)
	}
	defer func() { _ = rc.Close() }()
	out, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, moduleFileMode)
	if err != nil {
		return 0, fmt.Errorf("create %s: %w", name, err)
	}
	n, err := io.Copy(out, io.LimitReader(archiveStream{ctx, rc}, limit))
	closeErr := out.Close()
	if err != nil {
		return n, fmt.Errorf("write %s: %w", name, err)
	}
	if closeErr != nil {
		return n, fmt.Errorf("close %s: %w", name, closeErr)
	}
	return n, nil
}

type archiveStream struct {
	ctx context.Context
	in  io.Reader
}

func (r archiveStream) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.in.Read(b)
}

// archiveFolderName strips a known archive extension to name the per-mod
// folder (e.g. "Owner-Mod-1.0.0.zip" → "Owner-Mod-1.0.0").
func archiveFolderName(name string) string {
	lower := strings.ToLower(name)
	for _, ext := range []string{".tar.gz", ".tgz", ".zip"} {
		if strings.HasSuffix(lower, ext) {
			return name[:len(name)-len(ext)]
		}
	}
	return name
}

// contentSize sums the size of every regular file under dir.
func contentSize(dir fs.FS) int64 {
	var total int64
	_ = fs.WalkDir(dir, ".", func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, e := d.Info(); e == nil && info.Mode().IsRegular() {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func (h *handler) remove(w http.ResponseWriter, req *http.Request) {
	h.mutations.Lock()
	defer h.mutations.Unlock()
	if h.dir == "" {
		httpjson.Error(w, http.StatusNotImplemented, "mods are not configured for this game")
		return
	}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil || len(query["name"]) != 1 {
		httpjson.Error(w, http.StatusBadRequest, "expected one mod name")
		return
	}
	name, err := safeName(query.Get("name"))
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	root, err := h.openModsRoot()
	if err == nil {
		defer func() { _ = root.Close() }()
		if info, e := root.Lstat(name); e == nil && info.Mode().IsRegular() && !h.listed(name, info) {
			httpjson.Error(w, http.StatusBadRequest, "not an installed mod")
			return
		}
		if req.Context().Err() != nil {
			return
		}
		err = removeModEntry(root, name, h.extract)
	}
	if errors.Is(err, ErrEscapesRoot) {
		httpjson.Error(w, http.StatusBadRequest, "path escape attempt")
		return
	}
	if errors.Is(err, fs.ErrNotExist) {
		httpjson.Error(w, http.StatusNotFound, "no such mod")
		return
	}
	if err != nil {
		slog.Warn("mod remove", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, "could not remove mod")
		return
	}
	h.updateManifestInRoot(root, func(mods map[string]*ModMeta) {
		delete(mods, name)
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) extAllowed(name string) bool {
	if len(h.exts) == 0 {
		return true
	}
	lower := strings.ToLower(name)
	for _, e := range h.exts {
		if strings.HasSuffix(lower, e) {
			return true
		}
	}
	return false
}

// safeName accepts a bare filename and rejects anything that could escape
// the mods directory (path separators, "..", leading dot, control
// chars). Returns the cleaned base name.
func safeName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("name is required")
	}
	if name != filepath.Base(name) || name != path.Base(name) {
		return "", errors.New("name must not contain a path")
	}
	if name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return "", errors.New("invalid mod name")
	}
	if len(name) > 200 {
		return "", errors.New("name is too long")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return "", errors.New("name contains an illegal character")
		}
	}
	return name, nil
}
