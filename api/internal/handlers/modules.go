// Modules wires the OCI-backed module distribution surface:
//
//   - GET    /modules/sources           — list ModuleSources (registry config)
//   - GET    /modules/catalog           — merged catalog: per-module aggregate
//                                         across sources, with installation state
//   - GET    /modules                   — list installed Module CRs
//   - POST   /modules                   — install: create a Module CR
//   - GET    /modules/{name}/locales/{tag} — module translations for a language
//   - PATCH  /modules/{name}            — upgrade: patch spec.version
//   - DELETE /modules/{name}            — uninstall: delete the Module CR
//
// Catalog data is read directly from ModuleSource.status.modules — the
// operator pulls the registry on a schedule, the API just serves the
// cache. Installs go through the K8s API (Module CR creation) so the
// flow is identical whether driven from this handler or kubectl.

package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// MountModules wires the /modules surface onto r. namespace holds the
// uploaded bundle and translation ConfigMaps.
func MountModules(r chi.Router, k *kube.Client, namespace string) {
	mountModules(r, nil, k, namespace)
}

func mountModules(r chi.Router, reg *kube.Registry, k *kube.Client, namespace string) {
	h := modulesHandler{k: k, namespace: namespace}
	r.Route("/modules", func(r chi.Router) {
		r.Use(catalogAccess(reg, nil, k))
		r.Get("/", h.listInstalled)
		r.Post("/", h.install)
		r.Get("/sources", h.listSources)
		r.Post("/sources", h.createSource)
		r.Put("/sources/{name}", h.updateSource)
		r.Delete("/sources/{name}", h.deleteSource)
		r.Post("/sources/{name}/upload", h.uploadBundle)
		r.Delete("/sources/{name}/upload/{module}", h.deleteUpload)
		r.Get("/catalog", h.catalog)
		r.Route("/builder", func(r chi.Router) {
			r.Get("/archetypes", h.builderArchetypes)
			r.Post("/scaffold", h.builderScaffold)
			r.Post("/validate", h.builderValidate)
			r.Post("/preview", h.builderPreview)
			r.Post("/export", h.builderExport)
		})
		r.Get("/{name}/locales/{tag}", h.getLocales)
		r.Get("/{name}", h.getInstalled)
		r.Patch("/{name}", h.upgrade)
		r.Delete("/{name}", h.uninstall)
	})
}

type modulesHandler struct {
	k         *kube.Client
	namespace string
}

// SourceRef names one ModuleSource offering a catalog entry, with its
// type so the UI can badge where the module comes from.
type SourceRef struct {
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Versions      []string `json:"versions"`
	LatestVersion string   `json:"latestVersion,omitempty"`
}

// CatalogEntry is one row in the merged catalog response.
type CatalogEntry struct {
	Name        string   `json:"name"`
	DisplayName string   `json:"displayName,omitempty"`
	Summary     string   `json:"summary,omitempty"`
	Game        string   `json:"game,omitempty"`
	Categories  []string `json:"categories,omitempty"`
	Icon        string   `json:"icon,omitempty"`
	// Sources has no omitempty — the web client types it as a required
	// array and iterates it unguarded — so every construction site must
	// initialize it to []SourceRef{}, never leave it nil, or it marshals
	// as "sources": null and crashes the Modules page.
	Sources          []SourceRef `json:"sources"`
	Versions         []string    `json:"versions,omitempty"`
	LatestVersion    string      `json:"latestVersion,omitempty"`
	Digest           string      `json:"digest,omitempty"`
	Installed        bool        `json:"installed"`
	InstalledVersion string      `json:"installedVersion,omitempty"`
	InstalledFrom    string      `json:"installedFrom,omitempty"` // ModuleSource name
	ModuleName       string      `json:"moduleName,omitempty"`    // Module CR name (= template name)
	Phase            string      `json:"phase,omitempty"`
	LastError        string      `json:"lastError,omitempty"`
	// PinnedVersion is the Module's desired spec.version (what it's pinned
	// to), which can differ from InstalledVersion when a pin fails to
	// apply. Empty means "track latest".
	PinnedVersion string `json:"pinnedVersion,omitempty"`
	// Reason is the machine-readable Ready-condition reason (e.g.
	// "VersionUnavailable", "PullFailed"). Lets the UI act on WHY a module
	// failed — e.g. offer an update when the pinned version left the catalog.
	Reason string `json:"reason,omitempty"`
	// AppliedDigest is the bundle digest backing the installed version,
	// for auditability. Mirrors Module.status.appliedDigest.
	AppliedDigest string `json:"appliedDigest,omitempty"`
	// VerifiedDigest and VerifyPolicy mirror Module.status: the digest that
	// was actually signature-checked and under which policy, empty when no
	// verification ran. The web client uses VerifiedDigest (not the
	// source's current policy) to decide whether the solid "verified"
	// badge is warranted.
	VerifiedDigest string `json:"verifiedDigest,omitempty"`
	VerifyPolicy   string `json:"verifyPolicy,omitempty"`
	// PreviousVersion and PreviousDigest record the last-known-good the
	// operator rolls back to (Module.status). Surfaced read-only so the
	// UI can show a rollback target; the operator owns the rollback itself.
	PreviousVersion string `json:"previousVersion,omitempty"`
	PreviousDigest  string `json:"previousDigest,omitempty"`
}

type catalogResponse struct {
	Items []CatalogEntry `json:"items"`
}

type sourceListResponse struct {
	Items             []*unstructured.Unstructured `json:"items"`
	CanLinkCredential bool                         `json:"canLinkCredential"`
}

type installRequest struct {
	// Source is the ModuleSource name.
	Source string `json:"source"`
	// Module is the module name within the source.
	Module string `json:"module"`
	// Name is the resulting Module CR name (and GameTemplate name).
	// Defaults to Module when omitted.
	Name string `json:"name,omitempty"`
	// Version is an optional pin; empty tracks latest.
	Version string `json:"version,omitempty"`
}

type upgradeRequest struct {
	Version string `json:"version"`
}

func (h modulesHandler) listSources(w http.ResponseWriter, req *http.Request) {
	list, err := h.k.Dynamic.Resource(kube.GVRModuleSource).List(req.Context(), metav1.ListOptions{})
	u := h.moduleActor(w, req, err)
	if u == nil {
		return
	}
	out := sourceListResponse{Items: make([]*unstructured.Unstructured, 0, len(list.Items))}
	out.CanLinkCredential = isPanelSession(req.Context()) && u.IsPrimaryAdmin()
	for i := range list.Items {
		out.Items = append(out.Items, publicModuleSource(&list.Items[i]))
	}
	writeJSON(w, out)
}

func (h modulesHandler) listInstalled(w http.ResponseWriter, req *http.Request) {
	list, err := h.k.Dynamic.Resource(kube.GVRModule).List(req.Context(), metav1.ListOptions{})
	u := h.moduleActor(w, req, err)
	if u == nil {
		return
	}
	for i := range list.Items {
		list.Items[i] = *publicInstallation(req, u, &list.Items[i])
	}
	writeJSON(w, list)
}

func (h modulesHandler) getInstalled(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	mod, err := h.k.Dynamic.Resource(kube.GVRModule).Get(req.Context(), name, metav1.GetOptions{})
	u := h.moduleActor(w, req, err)
	if u == nil {
		return
	}
	writeJSON(w, publicInstallation(req, u, mod))
}

func (h modulesHandler) install(w http.ResponseWriter, req *http.Request) {
	var in installRequest
	if !decodeAccessRequest(w, req, &in) {
		return
	}
	if in.Source == "" || in.Module == "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("source and module are required"))
		return
	}
	name := in.Name
	if name == "" {
		name = in.Module
	}
	if !dnsLabelRE.MatchString(name) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("name must be a DNS label (lowercase, digits, hyphens)"))
		return
	}
	sourceUID, ok := h.installationSource(w, req, in.Source, in.Module, in.Version)
	if !ok {
		return
	}

	desired := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "Module",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"source":  map[string]any{"name": in.Source},
			"name":    in.Module,
			"version": in.Version,
		},
	}}
	if sourceUID != "" {
		desired.SetAnnotations(map[string]string{"gameplane.local/approved-source-uid": sourceUID})
	}
	created, err := h.k.Dynamic.Resource(kube.GVRModule).Create(req.Context(), desired, metav1.CreateOptions{})
	if u := h.moduleActor(w, req, err); u != nil {
		writeJSONCreated(w, publicInstallation(req, u, created))
	}
}

func (h modulesHandler) upgrade(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	var in upgradeRequest
	if !decodeAccessRequest(w, req, &in) {
		return
	}
	current, err := h.k.Dynamic.Resource(kube.GVRModule).Get(req.Context(), name, metav1.GetOptions{})
	if err != nil {
		h.moduleActor(w, req, err)
		return
	}
	if !identifiedCatalogObject(current, name) {
		http.Error(w, "module unavailable", http.StatusConflict)
		return
	}
	uid, ok := h.installationSource(w, req, strAt(current, "spec", "source", "name"), strAt(current, "spec", "name"), in.Version)
	if !ok {
		return
	}
	metadata := map[string]any{"uid": current.GetUID(), "resourceVersion": current.GetResourceVersion()}
	if uid != "" {
		metadata["annotations"] = map[string]any{"gameplane.local/approved-source-uid": uid}
	}
	patch := map[string]any{"metadata": metadata, "spec": map[string]any{"version": in.Version}}
	body, _ := json.Marshal(patch)
	updated, err := h.k.Dynamic.Resource(kube.GVRModule).Patch(
		req.Context(), name, types.MergePatchType, body, metav1.PatchOptions{},
	)
	if u := h.moduleActor(w, req, err); u != nil {
		writeJSON(w, publicInstallation(req, u, updated))
	}
}

func (h modulesHandler) uninstall(w http.ResponseWriter, req *http.Request) {
	name := chi.URLParam(req, "name")
	mod, err := h.k.Dynamic.Resource(kube.GVRModule).Get(req.Context(), name, metav1.GetOptions{})
	if h.moduleActor(w, req, err) == nil {
		return
	}
	if !identifiedCatalogObject(mod, name) {
		http.Error(w, "module unavailable", http.StatusConflict)
		return
	}
	// Surface the in-use blocker (set by the operator's finalizer) as a
	// 409 so the UI can render a useful error. Otherwise the Delete call
	// would succeed (DeletionTimestamp set) and the user would never be
	// told the resource is stuck on a finalizer.
	blocker, err := h.uninstallBlocker(req, mod)
	if h.moduleActor(w, req, err) == nil {
		return
	}
	if blocker != "" {
		httperr.WriteCode(w, req, http.StatusConflict, errors.New(blocker))
		return
	}
	if err := h.k.Dynamic.Resource(kube.GVRModule).Delete(req.Context(), name, moduleDeleteOptions(mod)); err != nil {
		httperr.Write(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// uninstallBlocker returns a non-empty string when the Module is still
// blocking its template's removal — typically a GameServer references
// the GameTemplate. The operator surfaces this on Module.status.lastError
// + Conditions[type=Ready].
func (h modulesHandler) uninstallBlocker(req *http.Request, mod *unstructured.Unstructured) (string, error) {
	// We only refuse early when the Module has already been observed to
	// be in-use AND a delete is being initiated; checking Phase=Failed
	// reason=InUse would be authoritative once a delete is in flight,
	// but pre-delete we use Status.AppliedTemplate + GameServer scan.
	tmpl, _, _ := unstructured.NestedString(mod.Object, "status", "appliedTemplate")
	if tmpl == "" {
		tmpl = mod.GetName()
	}
	servers, err := h.k.Dynamic.Resource(kube.GVRs["servers"]).List(req.Context(), metav1.ListOptions{})
	if err != nil {
		return "", err
	}
	// A module grant says nothing about which servers this caller may
	// discover. Check every name, including those shown to administrators.
	const hidden = "the module is still in use"
	ctx := req.Context()
	rt, u, cl := access.RuntimeFrom(ctx), auth.UserFromContext(ctx), scope.RequestedCluster(req)
	reads := map[string]*collectionRead{}
	var users []string
	for i := range servers.Items {
		ref, _, _ := unstructured.NestedString(servers.Items[i].Object, "spec", "templateRef", "name")
		if ref == tmpl {
			ns := servers.Items[i].GetNamespace()
			read := reads[ns]
			if read == nil {
				read = beginCollection(ctx, rt, h.k, cl, ns)
				if read == nil || u == nil {
					return hidden, nil
				}
				reads[ns] = read
			}
			b, visible := evaluateServer(ctx, rt, u.ID, cl, ns, &servers.Items[i])
			if !visible || !read.record(&servers.Items[i], b.Snapshot) {
				return hidden, nil
			}
			users = append(users, ns+"/"+servers.Items[i].GetName())
		}
	}
	if len(users) == 0 {
		return "", nil
	}
	for _, read := range reads {
		if _, ok := read.current(ctx); !ok || len(read.stale) > 0 {
			return hidden, nil
		}
	}
	return "GameTemplate \"" + tmpl + "\" is still in use by: " + joinNames(users), nil
}

func joinNames(in []string) string {
	out := ""
	for i, s := range in {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

// readyConditionReason returns the machine-readable reason of the Module's
// Ready condition (e.g. "VersionUnavailable"), or "" if absent.
func readyConditionReason(obj map[string]any) string {
	conds, found, _ := unstructured.NestedSlice(obj, "status", "conditions")
	if !found {
		return ""
	}
	for _, c := range conds {
		cm, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if t, _ := cm["type"].(string); t == "Ready" {
			r, _ := cm["reason"].(string)
			return r
		}
	}
	return ""
}

//   - every Module CR (installed state)
//
// into a single per-name aggregate.
func (h modulesHandler) catalog(w http.ResponseWriter, req *http.Request) {
	sources, err := h.k.Dynamic.Resource(kube.GVRModuleSource).List(req.Context(), metav1.ListOptions{})
	u := h.moduleActor(w, req, err)
	if u == nil {
		return
	}
	mods := &unstructured.UnstructuredList{}
	if canReadInstallations(req, u) {
		mods, err = h.k.Dynamic.Resource(kube.GVRModule).List(req.Context(), metav1.ListOptions{})
		if u = h.moduleActor(w, req, err); u == nil {
			return
		}
		if !canReadInstallations(req, u) {
			mods = &unstructured.UnstructuredList{}
		}
	}

	merged := map[string]*CatalogEntry{}
	for i := range sources.Items {
		src := &sources.Items[i]
		for _, m := range sourcePackages(src) {
			name, _ := m["name"].(string)
			e, ok := merged[name]
			if !ok {
				e = &CatalogEntry{Name: name}
				merged[name] = e
			}
			if dn, _ := m["displayName"].(string); dn != "" && e.DisplayName == "" {
				e.DisplayName = dn
			}
			if s, _ := m["summary"].(string); s != "" && e.Summary == "" {
				e.Summary = s
			}
			if g, _ := m["game"].(string); g != "" && e.Game == "" {
				e.Game = g
			}
			cats, _, _ := unstructured.NestedStringSlice(m, "categories")
			e.Categories = mergeCategories(e.Categories, cats)
			if ic, _ := m["icon"].(string); ic != "" && e.Icon == "" {
				e.Icon = ic
			}
			offering := moduleOffering(src, m)
			e.Sources = appendUniqueSource(e.Sources, offering)
			e.Versions = mergeVersions(e.Versions, offering.Versions)
			if lv := offering.LatestVersion; lv != "" && (e.LatestVersion == "" || semverDescending(lv, e.LatestVersion)) {
				e.LatestVersion = lv
				e.Digest, _ = m["digest"].(string)
			}
		}
	}

	for i := range mods.Items {
		mod := &mods.Items[i]
		modName, _, _ := unstructured.NestedString(mod.Object, "spec", "name")
		srcName, _, _ := unstructured.NestedString(mod.Object, "spec", "source", "name")
		appliedVersion, _, _ := unstructured.NestedString(mod.Object, "status", "appliedVersion")
		phase, _, _ := unstructured.NestedString(mod.Object, "status", "phase")
		appliedDigest, _, _ := unstructured.NestedString(mod.Object, "status", "appliedDigest")
		verifiedDigest, _, _ := unstructured.NestedString(mod.Object, "status", "verifiedDigest")
		verifyPolicy, _, _ := unstructured.NestedString(mod.Object, "status", "verifyPolicy")
		previousVersion, _, _ := unstructured.NestedString(mod.Object, "status", "previousVersion")
		previousDigest, _, _ := unstructured.NestedString(mod.Object, "status", "previousDigest")
		pinnedVersion, _, _ := unstructured.NestedString(mod.Object, "spec", "version")
		reason := readyConditionReason(mod.Object)

		e, ok := merged[modName]
		if !ok {
			// Installed but not (yet) in any catalog. Surface anyway so
			// the UI doesn't lose track of pending installs while the
			// source is mid-index. Sources must start non-nil — the field
			// has no `omitempty` (web/ types it as a required array), so a
			// nil slice here would marshal as "sources": null and crash
			// the Modules page.
			e = &CatalogEntry{Name: modName, Sources: []SourceRef{}}
			merged[modName] = e
		}
		e.Installed = true
		e.InstalledVersion = appliedVersion
		e.InstalledFrom = srcName
		e.ModuleName = mod.GetName()
		e.Phase = phase
		// Free-text errors can contain upstream URLs or server names.
		// The machine-readable reason is safe to return across scopes.
		e.AppliedDigest = appliedDigest
		e.VerifiedDigest = verifiedDigest
		e.VerifyPolicy = verifyPolicy
		e.PreviousVersion = previousVersion
		e.PreviousDigest = previousDigest
		e.PinnedVersion = pinnedVersion
		e.Reason = reason
	}

	out := catalogResponse{Items: make([]CatalogEntry, 0, len(merged))}
	for _, e := range merged {
		// Belt-and-suspenders: whatever path built e, Sources must never
		// serialize as null (see the CatalogEntry doc comment on Sources).
		if e.Sources == nil {
			e.Sources = []SourceRef{}
		}
		out.Items = append(out.Items, *e)
	}
	sort.Slice(out.Items, func(i, j int) bool {
		return out.Items[i].Name < out.Items[j].Name
	})
	writeJSON(w, out)
}

func appendUniqueSource(s []SourceRef, v SourceRef) []SourceRef {
	for _, x := range s {
		if x.Name == v.Name {
			return s
		}
	}
	return append(s, v)
}

// mergeVersions returns the union of a and b, semver-descending.
func mergeVersions(a, b []string) []string {
	seen := map[string]struct{}{}
	for _, v := range a {
		seen[v] = struct{}{}
	}
	for _, v := range b {
		if v != "" {
			seen[v] = struct{}{}
		}
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return semverDescending(out[i], out[j]) })
	return out
}

// mergeCategories unions a module's categories across the ModuleSources
// serving it. Dedupe is case-insensitive so "Survival" and "survival" do
// not become two chips; the first spelling seen wins, and input order is
// preserved so the dashboard's chip list is stable across reloads.
func mergeCategories(dst, src []string) []string {
	seen := make(map[string]struct{}, len(dst)+len(src))
	out := make([]string, 0, len(dst)+len(src))
	for _, list := range [][]string{dst, src} {
		for _, c := range list {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			k := strings.ToLower(c)
			if _, dup := seen[k]; dup {
				continue
			}
			seen[k] = struct{}{}
			out = append(out, c)
		}
	}
	return out
}
