package mods

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/GameplanePanel/gameplane/agent/internal/httpjson"
	"github.com/GameplanePanel/gameplane/netguard"
)

type installReq struct {
	URL  string `json:"url"`
	Name string `json:"name,omitempty"`
	// Replaces names an existing mod to swap out after the new one lands
	// (in-place upgrade): install new → remove old → swap manifest entry.
	Replaces string `json:"replaces,omitempty"`
	// Meta is the registry identity recorded in the manifest. Absent for a
	// plain URL install, which makes the result unmanaged.
	Meta   *ModMeta `json:"meta,omitempty"`
	Intent string   `json:"intent,omitempty"`
}

func (h *handler) install(w http.ResponseWriter, req *http.Request, scoped bool) {
	h.mutations.Lock()
	defer h.mutations.Unlock()
	if h.dir == "" || h.client == nil {
		httpjson.Error(w, http.StatusNotImplemented, "mod installs are not enabled for this game")
		return
	}
	var body installReq
	dec := json.NewDecoder(http.MaxBytesReader(w, req.Body, 4<<10))
	if scoped {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(&body); err != nil || dec.Decode(new(any)) != io.EOF {
		httpjson.Error(w, http.StatusBadRequest, "invalid json body")
		return
	}

	u, err := url.Parse(strings.TrimSpace(body.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		httpjson.Error(w, http.StatusBadRequest, "url must be an absolute http(s) URL")
		return
	}
	if !hostAllowed(u.Hostname(), h.allowed) {
		httpjson.Error(w, http.StatusForbidden, "download host is not allowed by this module")
		return
	}

	name := body.Name
	if name == "" {
		name = path.Base(u.Path)
	}
	name, err = safeName(name)
	if err != nil {
		httpjson.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if !h.extAllowed(name) {
		httpjson.Error(w, http.StatusBadRequest, "file type is not an accepted mod for this game")
		return
	}
	replaces := ""
	if body.Replaces != "" {
		replaces, err = safeName(body.Replaces)
		if err != nil {
			httpjson.Error(w, http.StatusBadRequest, "replaces: "+err.Error())
			return
		}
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
	publication := modPublication{root: root, name: installName, exclusive: scoped}
	if scoped {
		switch body.Intent {
		case "url":
			if replaces != "" || body.Meta != nil {
				httpjson.Error(w, http.StatusBadRequest, "invalid direct URL install")
				return
			}
		case "install":
			if replaces != "" || body.Meta == nil || strings.TrimSpace(body.Meta.Provider) == "" || strings.TrimSpace(body.Meta.ProjectID) == "" {
				httpjson.Error(w, http.StatusBadRequest, "invalid new installation")
				return
			}
		case "update":
			publication.previous = h.replacement(root, replaces, body.Meta)
			if publication.previous == nil {
				httpjson.Error(w, http.StatusConflict, "installed project changed")
				return
			}
			publication.exclusive = replaces != installName
		default:
			httpjson.Error(w, http.StatusBadRequest, "missing install intent")
			return
		}
	}
	// Inject registry credentials if available (e.g., Factorio mod-portal).
	// The provider is determined from the install request's metadata.
	provider := ""
	if body.Meta != nil {
		provider = body.Meta.Provider
	}
	downloadURL := injectModCreds(u.String(), provider)
	size, err := h.downloadInto(req.Context(), publication, downloadURL)
	switch {
	case errors.Is(err, errContentChanged):
		httpjson.Error(w, http.StatusConflict, "installed project changed")
		return
	case publication.exclusive && errors.Is(err, fs.ErrExist):
		httpjson.Error(w, http.StatusConflict, "mod already installed")
		return
	case errors.Is(err, errTooLarge):
		httpjson.Error(w, http.StatusRequestEntityTooLarge, "mod exceeds the size limit")
		return
	case errors.Is(err, netguard.ErrBlockedAddr) || errors.Is(err, errHostNotAllowed):
		httpjson.Error(w, http.StatusForbidden, "download was redirected to a disallowed address")
		return
	case errors.Is(err, errBadArchive):
		httpjson.Error(w, http.StatusBadGateway, "downloaded file is not a valid archive")
		return
	case err != nil:
		// Never reflect the raw error — it may carry internal addresses.
		slog.Warn("mod install failed", "host", u.Hostname())
		httpjson.Error(w, http.StatusBadGateway, "could not download the mod")
		return
	}

	// Do not delete an unrelated replacement if the previous name changed
	// after publication. Preserve the ledger entry on cleanup failures.
	if replaces != "" && replaces != installName {
		if !publication.previous.matches(root) {
			replaces = ""
		} else if rmErr := removeModEntry(root, replaces, h.extract); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			slog.Warn("mod replace cleanup", "name", replaces, "err", rmErr)
			replaces = ""
		}
	}
	meta := body.Meta
	if meta != nil {
		stamped := *meta
		u.User = nil
		u.RawQuery = ""
		u.Fragment = ""
		stamped.SourceURL = u.String()
		stamped.InstalledAt = time.Now().UTC().Format(time.RFC3339)
		meta = &stamped
	}
	h.updateManifestInRoot(root, func(mods map[string]*ModMeta) {
		delete(mods, replaces)
		if meta != nil {
			mods[installName] = meta
		} else {
			// A plain URL (re)install carries no identity — drop any stale
			// entry so the listing doesn't claim a provenance it lost.
			delete(mods, installName)
		}
	})
	httpjson.Write(w, http.StatusOK, Mod{Name: installName, Size: size, Meta: meta})
}
