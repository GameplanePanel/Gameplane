package mods

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
)

// upload receives a mod file as multipart form data (field "file") and
// installs it like a URL install: same name/extension/size checks, dot-temp
// + rename, archive extraction for extract loaders. Enabled whenever a mods
// directory is configured — an upload carries no SSRF risk, so it doesn't
// require the install (host allowlist) block. The manifest records provider
// "upload", which the update check skips.
func (h *handler) upload(w http.ResponseWriter, req *http.Request) {
	h.storeUpload(w, req, false)
}

func (h *handler) storeUpload(w http.ResponseWriter, req *http.Request, exclusive bool) {
	h.mutations.Lock()
	defer h.mutations.Unlock()
	if h.dir == "" {
		httpjson.Error(w, http.StatusNotImplemented, "mods are not configured for this game")
		return
	}
	maxBytes := h.maxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	// 1 MiB of multipart-framing headroom; the exact per-file cap is
	// enforced on the copy below.
	req.Body = http.MaxBytesReader(w, req.Body, maxBytes+(1<<20))
	reader, err := req.MultipartReader()
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, `multipart form with a "file" field is required`)
		return
	}
	// Stream into the mounted mods directory. FormFile spills large uploads
	// to the system temp directory, which is read-only in the sidecar.
	// Preserve ReadForm's default part-count bound as well as the byte cap.
	parts := 0
	errTooManyParts := errors.New("too many multipart parts")
	nextPart := func() (*multipart.Part, error) {
		part, partErr := reader.NextPart()
		if partErr != nil {
			return nil, partErr
		}
		parts++
		if parts > 1000 {
			return nil, errTooManyParts
		}
		return part, nil
	}
	file, err := nextPart()
	for err == nil && (file.FormName() != "file" || file.FileName() == "") {
		if _, err = io.Copy(io.Discard, file); err != nil {
			break
		}
		file, err = nextPart()
	}
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			httpjson.Error(w, http.StatusRequestEntityTooLarge, "mod exceeds the size limit")
			return
		}
		httpjson.Error(w, http.StatusBadRequest, `multipart form with a "file" field is required`)
		return
	}
	defer func() { _ = file.Close() }()

	_, fields, parseErr := mime.ParseMediaType(file.Header.Get("Content-Disposition"))
	if parseErr != nil || fields["filename"] != file.FileName() {
		httpjson.Error(w, http.StatusBadRequest, "invalid upload filename")
		return
	}
	name, err := safeName(file.FileName())
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.extAllowed(name) {
		httpjson.Error(w, http.StatusBadRequest, "file type is not an accepted mod for this game")
		return
	}
	installName := name
	if h.extract {
		installName = archiveFolderName(name)
	}
	if selected, err := safeName(installName); err != nil || selected != installName {
		httpjson.Error(w, http.StatusBadRequest, "invalid mod name")
		return
	}

	root, err := h.modsRoot(true)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, "mod directory is unavailable")
		return
	}
	defer func() { _ = root.Close() }()
	tmp, err := newModTemp(root, ".up-")
	if err != nil {
		httpjson.Error(w, http.StatusInternalServerError, "could not store the upload")
		return
	}
	defer tmp.discard()
	n, err := io.Copy(tmp.file, io.LimitReader(file, maxBytes+1))
	// Consume remaining parts before publishing, preserving the request cap
	// and rejecting truncated multipart bodies without using a temp directory.
	for err == nil && n <= maxBytes {
		part, nextErr := nextPart()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			err = nextErr
			break
		}
		if part.FormName() == "file" {
			httpjson.Error(w, http.StatusBadRequest, "only one file is accepted")
			return
		}
		_, err = io.Copy(io.Discard, part)
	}
	if err != nil || n > maxBytes {
		var tooLarge *http.MaxBytesError
		if n > maxBytes || errors.As(err, &tooLarge) {
			httpjson.Error(w, http.StatusRequestEntityTooLarge, "mod exceeds the size limit")
			return
		}
		if errors.Is(err, errTooManyParts) {
			httpjson.Error(w, http.StatusBadRequest, "too many multipart parts")
			return
		}
		slog.Warn("mod upload copy", "err", err)
		httpjson.Error(w, http.StatusInternalServerError, "could not store the upload")
		return
	}
	p := modPublication{root: root, name: installName, exclusive: exclusive}
	if err := p.installTemp(req.Context(), tmp, h.extract, maxBytes); err != nil {
		switch {
		case exclusive && errors.Is(err, fs.ErrExist), errors.Is(err, errContentChanged):
			httpjson.Error(w, http.StatusConflict, "mod already installed")
		case errors.Is(err, errBadArchive), errors.Is(err, errSymlinkEntry):
			httpjson.Error(w, http.StatusBadRequest, "uploaded file is not a valid archive")
		case errors.Is(err, errTooLarge):
			httpjson.Error(w, http.StatusRequestEntityTooLarge, "mod exceeds the size limit")
		case errors.Is(err, ErrEscapesRoot):
			httpjson.Error(w, http.StatusBadRequest, "invalid mod path")
		default:
			slog.Warn("mod upload publish", "err", err)
			httpjson.Error(w, http.StatusInternalServerError, "could not store the upload")
		}
		return
	}
	meta := &ModMeta{
		Provider:    "upload",
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	h.updateManifestInRoot(root, func(mods map[string]*ModMeta) {
		mods[installName] = meta
	})
	httpjson.Write(w, http.StatusOK, Mod{Name: installName, Size: n, Meta: meta})
}
