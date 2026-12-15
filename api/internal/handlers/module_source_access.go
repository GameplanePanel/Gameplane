package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/bundlefetch/source"
)

// ModuleSource verification keys contain a public cosign key used locally.
// Only the fetch credentials below are forwarded to a remote recipient.
type moduleTransport struct {
	kind, raw, secret string
	insecure          bool
}

func readModuleTransport(spec map[string]any) moduleTransport {
	kind, _, _ := unstructured.NestedString(spec, "type")
	if kind == "" {
		kind = "oci"
	}
	key := "secretRef"
	if kind == "oci" {
		key = "pullSecretRef"
	}
	secret, _, _ := unstructured.NestedString(spec, kind, key, "name")
	endpoint, _, _ := unstructured.NestedString(spec, kind, "url")
	insecure, _, _ := unstructured.NestedBool(spec, kind, "insecure")
	return moduleTransport{kind: kind, raw: endpoint, secret: secret, insecure: insecure}
}

type moduleLocation struct {
	public, user, query, fragment string
}

func (p moduleLocation) private() bool {
	return p.user != "" || p.query != "" || p.fragment != ""
}

func (p moduleLocation) reuses(q moduleLocation) bool {
	return p.user != "" && p.user == q.user || p.query != "" && p.query == q.query || p.fragment != "" && p.fragment == q.fragment
}

// An OCI registry may include a port without a scheme. Parsing it as an
// ordinary URL would treat the host as a scheme and leave an opaque path.
func moduleURL(kind, raw string) moduleLocation {
	if kind == "git" && source.IsSCPLikeURL(raw) {
		user, host, _ := strings.Cut(raw, "@")
		if user == "git" {
			user = ""
		}
		host, fragment, _ := strings.Cut(host, "#")
		host, query, _ := strings.Cut(host, "?")
		return moduleLocation{public: "git@" + host, user: user, query: query, fragment: fragment}
	}
	registry := kind == "oci" && !strings.Contains(raw, "://")
	if registry {
		raw = "//" + raw
	}
	v, err := url.Parse(raw)
	if err != nil || v.Opaque != "" || v.Hostname() == "" {
		return moduleLocation{}
	}
	p := moduleLocation{user: v.User.String(), query: v.RawQuery, fragment: v.Fragment}
	if kind == "git" && v.Scheme == "ssh" && p.user == "git" {
		p.user = ""
	} else {
		v.User = nil
	}
	v.RawQuery = ""
	v.ForceQuery = false
	v.Fragment = ""
	v.RawFragment = ""
	p.public = v.String()
	if registry {
		p.public = strings.TrimPrefix(p.public, "//")
	}
	return p
}

func (t moduleTransport) valid() bool {
	switch t.kind {
	case "git":
		return source.CheckGitURL(t.raw) == nil
	case "http":
		return source.CheckHTTPURL(t.raw, t.insecure) == nil
	}
	return true
}

func (h modulesHandler) acceptSource(w http.ResponseWriter, r *http.Request, existing *unstructured.Unstructured, spec map[string]any) bool {
	if existing != nil && existing.GetDeletionTimestamp() != nil {
		httperr.WriteCode(w, r, http.StatusConflict, errors.New("module source is being deleted"))
		return false
	}
	next := readModuleTransport(spec)
	if next.raw == "" {
		return true
	}
	visible := moduleURL(next.kind, next.raw)
	if visible.public == "" || !next.valid() {
		httperr.WriteCode(w, r, http.StatusBadRequest, errors.New("invalid module source endpoint"))
		return false
	}
	var old moduleTransport
	if existing != nil {
		current, _, _ := unstructured.NestedMap(existing.Object, "spec")
		old = readModuleTransport(current)
	}
	prior := moduleURL(old.kind, old.raw)
	if old.kind == next.kind && next.raw == prior.public && next.raw != old.raw {
		// A PUT of the projected value leaves the original URL intact.
		if err := unstructured.SetNestedField(spec, old.raw, next.kind, "url"); err != nil {
			httperr.Write(w, r, err)
			return false
		}
		next.raw = old.raw
		visible = prior
	}
	if old == next {
		return true
	}

	// An unchanged hidden URL can stay attached to this transport. A new
	// recipient or a TLS change needs new credentials, even for an admin.
	changed := old.kind != next.kind || old.raw != next.raw || old.insecure != next.insecure
	admin := auth.UserFromContext(r.Context()).IsPrimaryAdmin()
	if changed && visible.private() && (!admin || visible.reuses(prior)) ||
		next.secret != "" && (!admin || old.secret == next.secret) {
		http.Error(w, "module source credential link denied", http.StatusForbidden)
		return false
	}
	if next.secret == "" {
		return true
	}
	list, err := h.k.Dynamic.Resource(kube.GVRModuleSource).List(r.Context(), metav1.ListOptions{})
	if err != nil {
		httperr.Write(w, r, err)
		return false
	}
	for i := range list.Items {
		other, _, _ := unstructured.NestedMap(list.Items[i].Object, "spec")
		link := readModuleTransport(other)
		if link.secret == next.secret && link != next {
			http.Error(w, "module source credential link denied", http.StatusForbidden)
			return false
		}
	}
	return true
}
