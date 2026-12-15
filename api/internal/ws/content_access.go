package ws

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type modIdentity struct {
	Provider      string `json:"provider"`
	ProjectID     string `json:"projectId,omitempty"`
	ProjectName   string `json:"projectName,omitempty"`
	VersionID     string `json:"versionId,omitempty"`
	VersionNumber string `json:"versionNumber,omitempty"`
	Loader        string `json:"loader,omitempty"`
	GameVersion   string `json:"gameVersion,omitempty"`
	InstalledAt   string `json:"installedAt,omitempty"`
}
type contentEntry struct {
	Name    string       `json:"name"`
	Size    int64        `json:"size"`
	ModTime string       `json:"modTime,omitempty"`
	Meta    *modIdentity `json:"meta,omitempty"`
}

type installInput struct {
	URL      string       `json:"url"`
	Name     string       `json:"name,omitempty"`
	Replaces string       `json:"replaces,omitempty"`
	Meta     *modIdentity `json:"meta,omitempty"`
	Intent   string       `json:"intent,omitempty"`
}

const modUploadBodyLimit = 512 << 20

func (p *proxy) contentHTTP(path string) http.HandlerFunc {
	return p.agentRoute(func(selected *proxy) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			b, bound := access.ServerFrom(r.Context())
			if !bound {
				if access.RuntimeFrom(r.Context()) != nil {
					http.Error(w, "content unavailable", http.StatusForbidden)
					return
				}
				if path == "/mods/upload" {
					selected.httpProxyLimit(path, modUploadBodyLimit)(w, r)
				} else {
					selected.httpProxy(path)(w, r)
				}
				return
			}
			if selected.remoteUID == "" || selected.remoteUID != b.Server.Target.UID || !selected.matchesSelection(r) {
				http.NotFound(w, r)
				return
			}
			if path == "/mods/upload" {
				writeContentResult(w, r, selected.httpProxyLimit(gatewayprotocol.ScopedMods+"/upload", modUploadBodyLimit))
				return
			}
			if path == "/mods/install" {
				selected.contentInstall(w, r, b)
				return
			}
			if r.Method == http.MethodDelete {
				query, err := url.ParseQuery(r.URL.RawQuery)
				if err != nil || len(query["name"]) != 1 || strings.TrimSpace(query.Get("name")) == "" {
					http.Error(w, "invalid content selection", http.StatusBadRequest)
					return
				}
			}
			buf, ok := gameResult(r, selected.httpProxy(gatewayprotocol.ScopedMods))
			if !ok {
				http.Error(w, "content unavailable", gameErrorStatus(buf.status))
				return
			}
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			var out []contentEntry
			if json.Unmarshal(buf.body.Bytes(), &out) != nil || out == nil {
				http.Error(w, "content unavailable", http.StatusBadGateway)
				return
			}
			if !StreamAuthorized(r.Context()) {
				http.Error(w, "content unavailable", http.StatusForbidden)
				return
			}
			// The agent's internal manifest may contain download URLs with query credentials.
			writeJSON(w, out)
		}
	})
}

func (p *proxy) contentInstall(w http.ResponseWriter, r *http.Request, b access.Binding) {
	var body installInput
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<10))
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || !strictjson.UniqueFields(json.NewDecoder(bytes.NewReader(raw))) ||
		dec.Decode(&body) != nil || !errors.Is(dec.Decode(new(any)), io.EOF) ||
		body.Meta == nil && strings.TrimSpace(body.URL) == "" {
		http.Error(w, "invalid content selection", http.StatusBadRequest)
		return
	}
	op := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/mods/install"}
	id := "content.installUrl"
	requested := body.Intent
	body.Intent = "url"
	if body.Meta != nil {
		id = "content.install"
		body.Intent = "install"
		if body.Replaces != "" {
			id = "content.update"
			body.Intent = "update"
		}
	}
	if requested != "" && requested != body.Intent {
		http.Error(w, "invalid content selection", http.StatusBadRequest)
		return
	}
	if !rbac.BindContentIntent(r.Context(), id) ||
		access.ContentDecision(r.Context(), b, id, op, true, nil).Status != access.Permitted ||
		!StreamAuthorized(r.Context()) {
		http.Error(w, "content unavailable", http.StatusForbidden)
		return
	}
	if body.Meta == nil {
		if body.Replaces != "" {
			http.Error(w, "direct URL replacement unavailable", http.StatusForbidden)
			return
		}
	} else {
		m := body.Meta
		if p.resolveContent == nil {
			http.Error(w, "catalog unavailable", http.StatusServiceUnavailable)
			return
		}
		f, err := p.resolveContent(r.Context(), b.Server, m.Provider, m.ProjectID, m.VersionID, body.URL)
		if err != nil {
			http.Error(w, "catalog artifact unavailable", http.StatusBadRequest)
			return
		}
		body.URL, body.Name = f.URL, f.Name
		body.Meta = &modIdentity{Provider: m.Provider, ProjectID: m.ProjectID, VersionID: m.VersionID, VersionNumber: f.VersionName, GameVersion: f.GameVersion, Loader: f.Loader}
	}
	encoded, err := json.Marshal(body)
	if err != nil || len(encoded) > 4<<10 {
		http.Error(w, "invalid install", http.StatusBadRequest)
		return
	}
	req := r.Clone(r.Context())
	req.Body = io.NopCloser(bytes.NewReader(encoded))
	req.ContentLength = int64(len(encoded))
	writeContentResult(w, req, p.httpProxy(gatewayprotocol.ScopedMods+"/install"))
}

func writeContentResult(w http.ResponseWriter, req *http.Request, send http.HandlerFunc) {
	buf, ok := gameResult(req, send)
	if !ok {
		http.Error(w, "content install failed", gameErrorStatus(buf.status))
		return
	}
	var out contentEntry
	if json.Unmarshal(buf.body.Bytes(), &out) != nil || out.Name == "" {
		http.Error(w, "invalid content result", http.StatusBadGateway)
		return
	}
	writeJSON(w, out)
}
