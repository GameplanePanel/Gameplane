package ws

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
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
				if path == "/mods/upload" {
					selected.httpProxyLimit(path, modUploadBodyLimit)(w, r)
				} else {
					selected.httpProxy(path)(w, r)
				}
				return
			}
			if selected.remoteUID != b.Server.Target.UID {
				http.NotFound(w, r)
				return
			}
			if path == "/mods/upload" {
				selected.httpProxyLimit("/scoped/mods/upload", modUploadBodyLimit)(w, r)
				return
			}
			if path == "/mods/install" {
				selected.contentInstall(w, r, b)
				return
			}
			if r.Method == "DELETE" {
				selected.httpProxy(path)(w, r)
				return
			}
			buf, ok := gameResult(r, selected.httpProxy(path))
			if !ok {
				http.Error(w, "content unavailable", gameErrorStatus(buf.status))
				return
			}
			var out []contentEntry
			if json.Unmarshal(buf.body.Bytes(), &out) != nil {
				http.Error(w, "content unavailable", http.StatusBadGateway)
				return
			}
			// The agent's internal manifest may contain download URLs with query credentials.
			writeJSON(w, out)
		}
	})
}

func (p *proxy) contentInstall(w http.ResponseWriter, r *http.Request, b access.Binding) {
	var body installInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid content selection", http.StatusBadRequest)
		return
	}
	op := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/mods/install"}
	id := "content.installUrl"
	body.Intent = "url"
	if body.Meta != nil {
		id = "content.install"
		body.Intent = "install"
		if body.Replaces != "" {
			id = "content.update"
			body.Intent = "update"
		}
	}
	if access.ContentDecision(r.Context(), b, id, op, true, nil).Status != access.Permitted {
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
	if err != nil {
		http.Error(w, "invalid install", http.StatusBadRequest)
		return
	}
	req := r.Clone(r.Context())
	req.Body = io.NopCloser(bytes.NewReader(encoded))
	req.ContentLength = int64(len(encoded))
	buf, ok := gameResult(req, p.httpProxy("/scoped/mods/install"))
	if !ok {
		http.Error(w, "content install failed", gameErrorStatus(buf.status))
		return
	}
	var out contentEntry
	if json.Unmarshal(buf.body.Bytes(), &out) != nil {
		http.Error(w, "invalid content result", http.StatusBadGateway)
		return
	}
	writeJSON(w, out)
}
