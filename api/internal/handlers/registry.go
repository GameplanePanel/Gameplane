package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// errNoRegistry signals that a server's template declares no browsable mod
// registry (or the requested provider isn't declared/available). Mapped to
// 501 so the dashboard hides Browse and falls back to install-by-URL.
var errNoRegistry = errors.New("no mod registry for this server")

// Install-body validation errors (400).
var (
	errModpackProject     = errors.New("project (or ref) is required and may only contain letters, digits, '.', '_' and '-' (max 128)")
	errModpackVersion     = errors.New("version may only contain letters, digits, '.', '_' and '-' (max 64)")
	errModpackBackupFirst = errors.New("backupFirst must be true or false")
)

// registrySet is the subset of *registry.Set the handler needs, so tests
// can inject a fake. Available reports whether an engine is usable (e.g.
// CurseForge needs an API key). Both methods take context for lazy key
// resolution.
type registrySet interface {
	For(ctx context.Context, cfg registry.Config) (registry.Provider, bool)
	Available(ctx context.Context, provider string) bool
}

// MountRegistry wires read-only mod-registry browse onto r. Routes are
// server-scoped so the API resolves the active version's loader and
// game-version token from the cluster (the operator is authoritative). A
// game may declare multiple providers; the client picks one via ?provider=.
//
// This legacy mount holds a home-cluster client and rejects remote requests.
// Production uses MountRegistryWithRegistry for selected-cluster workloads.
func MountRegistry(r chi.Router, k *kube.Client, reg registrySet) {
	mountRegistry(r, &registryHandler{k: k, reg: reg})
}

// MountRegistryWithRegistry resolves servers and templates in the selected
// cluster. The provider set and its administrator-managed credentials remain
// central; selecting a cluster never selects a different credential store.
func MountRegistryWithRegistry(r chi.Router, clients *kube.Registry, reg registrySet) {
	MountRegistryWithOptions(r, clients, reg, RegistryOptions{})
}

// RegistryOptions carries the optional collaborators of the modpack routes.
// The zero value is valid: no explicit audit rows, key sharing always reads as
// off, and missing-file reads report "unknown". Legacy adoption belongs to
// the elected background worker and never runs from a GET.
type RegistryOptions struct {
	// Audit records one explicit row per modpack install/change/remove.
	Audit *audit.Auditor
	// Home is the control-plane client that holds the managed registry key
	// Secret (central, never the selected cluster); ControlNS is its namespace.
	Home      *kube.Client
	ControlNS string
	// Files reads small files from a server's data volume through its agent.
	Files AgentFileReader
}

// MountRegistryWithOptions is MountRegistryWithRegistry plus RegistryOptions.
func MountRegistryWithOptions(r chi.Router, clients *kube.Registry, reg registrySet, opts RegistryOptions) {
	mountRegistry(r, &registryHandler{
		clients: clients, reg: reg,
		audit: opts.Audit, home: opts.Home, controlNS: opts.ControlNS, files: opts.Files,
	})
}

func mountRegistry(r chi.Router, h *registryHandler) {
	r.Get("/servers/{name}/mods/registry/providers", h.providers)
	r.Get("/servers/{name}/mods/registry/search", h.search)
	r.Get("/servers/{name}/mods/registry/projects/{project}/versions", h.versions)
	r.Get("/servers/{name}/mods/registry/projects/{project}/modpack", h.modpackDeps)
	r.Get("/servers/{name}/modpack", h.getModpack)
	r.Post("/servers/{name}/modpack", h.installModpack)
	r.Delete("/servers/{name}/modpack", h.removeModpack)
}

type registryHandler struct {
	clients   *kube.Registry
	k         *kube.Client
	reg       registrySet
	audit     *audit.Auditor
	home      *kube.Client
	controlNS string
	files     AgentFileReader
}

// providerInfo is one entry of the providers listing the dashboard uses to
// build its provider switch.
type providerInfo struct {
	Provider              string `json:"provider"`
	Available             bool   `json:"available"`
	Modpacks              bool   `json:"modpacks"`
	ModsBrowse            bool   `json:"modsBrowse"`
	ModpacksBlockedReason string `json:"modpacksBlockedReason"`
}

// providers lists the registries this server's template declares, marking
// which are usable (engine configured) and which offer modpacks. The
// dashboard shows a provider switch from this.
func (h *registryHandler) providers(w http.ResponseWriter, req *http.Request) {
	target, ok := loadModTarget(w, req, h.clients, h.k)
	if !ok {
		return
	}
	declared := registryProviders(target.template)
	out := make([]providerInfo, 0, len(declared))
	for _, p := range declared {
		out = append(out, providerInfo{
			Provider:              p.provider,
			Available:             h.reg != nil && h.reg.Available(req.Context(), p.provider),
			Modpacks:              p.modpacks != nil,
			ModsBrowse:            !p.modpacksOnly,
			ModpacksBlockedReason: h.modpacksBlockedReason(req.Context(), target, p),
		})
	}
	if target.stillReadable(w, req) {
		writeJSON(w, out)
	}
}

func (h *registryHandler) search(w http.ResponseWriter, req *http.Request) {
	target, ok := loadModTarget(w, req, h.clients, h.k)
	if !ok {
		return
	}
	p, loader, gameVersion, err := h.resolve(req.Context(), target, req.URL.Query().Get("provider"))
	if err != nil {
		h.writeResolveErr(w, req, err)
		return
	}
	limit, _ := strconv.Atoi(req.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(req.URL.Query().Get("offset"))
	if offset < 0 {
		// A negative offset would reach a negative slice index in several
		// engines' client-side pagination (nexus.go, thunderstore.go,
		// factorio.go all do matched[q.Offset:] after the
		// q.Offset >= len(matched) bounds check, which a negative offset
		// slips past) — clamp here once rather than in every engine.
		offset = 0
	}
	typ := req.URL.Query().Get("type")
	if typ == "modpack" && allLoadersRequested(req) {
		// FR-014: "All loaders" lists packs for every loader and Minecraft
		// version, so the server's facets do not narrow the search.
		loader, gameVersion = "", ""
	}
	res, err := p.Search(req.Context(), registry.SearchQuery{
		Term:        req.URL.Query().Get("q"),
		Loader:      loader,
		GameVersion: gameVersion,
		ProjectType: typ,
		Category:    req.URL.Query().Get("category"),
		Sort:        req.URL.Query().Get("sort"),
		Limit:       limit,
		Offset:      offset,
	})
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadGateway, errors.New("mod registry search failed"))
		return
	}
	if target.stillReadable(w, req) {
		writeJSON(w, res)
	}
}

func (h *registryHandler) versions(w http.ResponseWriter, req *http.Request) {
	target, ok := loadModTarget(w, req, h.clients, h.k)
	if !ok {
		return
	}
	p, loader, gameVersion, err := h.resolve(req.Context(), target, req.URL.Query().Get("provider"))
	if err != nil {
		h.writeResolveErr(w, req, err)
		return
	}
	project := chi.URLParam(req, "project")
	if !validProjectID(project) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid project id"))
		return
	}
	typ := req.URL.Query().Get("type")
	allLoaders := typ == "modpack" && allLoadersRequested(req)
	prior, bound := access.ServerFrom(req.Context())
	if allLoaders {
		if !bound || !prior.CanViewVersion(req.Context()) {
			accountDenied(w, req)
			return
		}
		target.needsVersionView = true
	}
	filter := registry.Filter{Loader: loader, GameVersion: gameVersion, ProjectType: typ}
	if allLoaders {
		filter.Loader, filter.GameVersion = "", ""
	}
	res, err := p.Versions(req.Context(), project, filter)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadGateway, errors.New("mod registry versions failed"))
		return
	}
	if allLoaders {
		// FR-014: keep only the pack versions this server's template can run,
		// each naming the template version it runs on. An entry the key check
		// blocks is never offered; its verdict is computed once per entry.
		prov, _ := pickProvider(target.template, req.URL.Query().Get("provider"))
		ctx := req.Context()
		live, currentPolicy := target.currentBinding(ctx)
		if !currentPolicy {
			accountDenied(w, req)
			return
		}
		current := currentServerVersionID(target)
		unblocked := map[string]bool{}
		allowed := func(entry map[string]any) bool {
			id := entryID(entry)
			if id == "" {
				return false
			}
			ok, seen := unblocked[id]
			if !seen {
				ok = (id == current || canSelectPackVersion(req, prior, id) && canSelectPackVersion(req, live, id)) &&
					h.blockedReasonFor(ctx, target, prov, entry) == ""
				unblocked[id] = ok
			}
			return ok
		}
		res = matchServerVersionsFrom(target.template, serverVersionEntry(target.template, target.server), res, allowed)
	}
	if target.stillReadable(w, req) {
		writeJSON(w, res)
	}
}

// modpackDeps resolves a modpack into the dependency files the dashboard
// then installs one-by-one via /mods/install (deps-mode providers, e.g.
// Thunderstore).
func (h *registryHandler) modpackDeps(w http.ResponseWriter, req *http.Request) {
	target, ok := loadModTarget(w, req, h.clients, h.k)
	if !ok {
		return
	}
	p, _, _, err := h.resolve(req.Context(), target, req.URL.Query().Get("provider"))
	if err != nil {
		h.writeResolveErr(w, req, err)
		return
	}
	project := chi.URLParam(req, "project")
	if !validProjectID(project) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid project id"))
		return
	}
	files, err := p.ModpackDeps(req.Context(), project)
	if err != nil {
		httperr.WriteCode(w, req, http.StatusBadGateway, errors.New("resolve modpack failed"))
		return
	}
	if target.stillReadable(w, req) {
		writeJSON(w, files)
	}
}

// installModpack records an env-mode modpack (e.g. Modrinth, CurseForge, FTB
// on itzg) as GameServer.spec.modpack. It never touches spec.env: the operator
// renders the pack env and rolls the server out (spec 035, core rule 10).
// Deps-mode providers (no refEnv) are installed via modpackDeps +
// /mods/install instead, so they get a 409 here. The body is either the new
// {provider, project, version, title, versionName, backupFirst} (version
// required) or the legacy {"ref"} with ?provider= (project = ref, no pinned
// version). Check the target image's key-sharing policy before sending the
// selected version to its provider.
func (h *registryHandler) installModpack(w http.ResponseWriter, req *http.Request) {
	target, ok := loadModTarget(w, req, h.clients, h.k)
	if !ok {
		return
	}
	var body modpackInstallBody
	req.Body = http.MaxBytesReader(w, req.Body, 4<<10)
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if body.Provider != "" && req.URL.Query().Has("provider") && body.Provider != req.URL.Query().Get("provider") {
		httperr.WriteCode(w, req, http.StatusBadRequest, errModpackProject)
		return
	}
	providerName := body.Provider
	if providerName == "" {
		providerName = req.URL.Query().Get("provider")
	}
	prov, ok := pickProvider(target.template, providerName)
	if !ok || prov.modpacks == nil {
		httperr.WriteCode(w, req, http.StatusNotImplemented, errNoRegistry)
		return
	}
	if prov.modpacks.refEnv == "" {
		httperr.WriteCode(w, req, http.StatusConflict,
			errors.New("this provider installs modpacks per dependency; install the resolved mods instead"))
		return
	}
	legacy := strings.TrimSpace(body.Project) == "" && strings.TrimSpace(body.Ref) != ""
	if err := normalizeModpackBody(&body); err != nil {
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return
	}
	if !legacy && body.Version == "" {
		httperr.WriteMessage(w, req, messages.New("server.modpack.version_required", nil))
		return
	}
	id := "content.packInstall"
	if currentModpack(target.server) != nil {
		id = "content.packReplace"
	}
	op := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/modpack"}
	destination, admitted := requirePackApproval(w, req, target, id, body.BackupFirst, op)
	if !admitted {
		return
	}
	runEntry, changeVersion, reason := packVersionSelection(req, target, body)
	if reason != "" {
		httperr.WriteMessage(w, req, messages.New(reason, nil))
		return
	}
	target.needsVersionView = body.ServerVersion != "" || body.CustomVersion != nil
	if h.blockedReasonFor(req.Context(), target, prov, runEntry) != "" {
		httperr.WriteMessage(w, req, messages.New("server.modpack.key_required", nil))
		return
	}
	if err := h.admitPackVersion(req, prov, &body, runEntry); err != nil {
		switch {
		case errors.Is(err, errServerVersionMismatch):
			httperr.WriteMessage(w, req, messages.New("server.modpack.server_version_mismatch", nil))
		case errors.Is(err, errNoRegistry):
			h.writeResolveErr(w, req, err)
		default:
			httperr.WriteCode(w, req, http.StatusBadGateway, errors.New("modpack version unavailable"))
		}
		return
	}
	if modpackChangeInProgress(target.server) {
		httperr.WriteMessage(w, req, messages.New("server.modpack.change_in_progress", nil))
		return
	}
	action := "install"
	if cur := currentModpack(target.server); cur != nil && cur.Provider == prov.provider && cur.Project == body.Project {
		action = "change"
	}
	spec := modpackSpecFrom(prov.provider, body)
	// A fresh id per request: a repeat POST of the same choice after
	// BackupFailed is then a new spec value (new generation), which tells the
	// operator to start a new change.
	requestID, err := newModpackRequestID()
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	spec["requestId"] = requestID
	var serverSwitch string
	if changeVersion != nil {
		serverSwitch = currentServerVersionID(target) + "->" + *changeVersion
	}
	h.pinPack(req, target, id, body.BackupFirst, op, destination, changeVersion)
	updated, err := updateModTarget(req.Context(), target, func(current *unstructured.Unstructured) {
		destination.stamp(current)
		// SetNestedMap only fails on a non-map parent; spec is always a map here.
		_ = unstructured.SetNestedMap(current.Object, spec, "spec", "modpack")
		if changeVersion != nil {
			_ = setServerVersion(current, *changeVersion)
		}
		// A removal whose backup failed leaves its request behind, and an
		// adopted legacy pin would hold back the new pack; installing a pack
		// supersedes both.
		if ann := current.GetAnnotations(); ann != nil {
			delete(ann, modpackRemoveAnnotation)
			delete(ann, modpackAdoptedAnnotation)
			current.SetAnnotations(ann)
		}
	})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	h.auditModpack(req, target.server.GetName(), action, prov.provider, body.Project, body.Version, serverSwitch)
	writeJSONStatus(w, http.StatusAccepted, h.modpackViewFor(req, target, updated, false))
}

// providerFor returns the central engine for a template's declared provider,
// or false when the engine is not configured.
func (h *registryHandler) providerFor(ctx context.Context, prov providerCfg) (registry.Provider, bool) {
	if h.reg == nil {
		return nil, false
	}
	return h.reg.For(ctx, prov.config())
}

// resolve picks the requested provider from the selected server's template,
// returning its central engine and the selected server's version filters.
func (h *registryHandler) resolve(ctx context.Context, target *modTarget, providerName string) (registry.Provider, string, string, error) {
	prov, ok := pickProvider(target.template, providerName)
	if !ok {
		return nil, "", "", errNoRegistry
	}
	p, ok := h.providerFor(ctx, prov)
	if !ok {
		return nil, "", "", errNoRegistry
	}
	loader, gameVersion := entryLoaderGameVersion(serverVersionEntry(target.template, target.server))
	return p, loader, gameVersion, nil
}

func (h *registryHandler) writeResolveErr(w http.ResponseWriter, req *http.Request, err error) {
	if errors.Is(err, errNoRegistry) {
		httperr.WriteCode(w, req, http.StatusNotImplemented, err)
		return
	}
	httperr.Write(w, req, err)
}

type envKV struct {
	Name  string
	Value string
}

// setEnvVars merges apply into GameServer.spec.env in place: existing
// entries of the same name are overwritten, new ones appended (in order).
func setEnvVars(gs *unstructured.Unstructured, apply []envKV) {
	override := make(map[string]string, len(apply))
	order := make([]string, 0, len(apply))
	for _, kv := range apply {
		if _, seen := override[kv.Name]; !seen {
			order = append(order, kv.Name)
		}
		override[kv.Name] = kv.Value
	}

	existing, _, _ := unstructured.NestedSlice(gs.Object, "spec", "env")
	out := make([]any, 0, len(existing)+len(apply))
	done := map[string]bool{}
	for _, item := range existing {
		m, isMap := item.(map[string]any)
		if !isMap {
			out = append(out, item)
			continue
		}
		nm, _ := m["name"].(string)
		if v, ok := override[nm]; ok {
			out = append(out, map[string]any{"name": nm, "value": v})
			done[nm] = true
			continue
		}
		out = append(out, item)
	}
	for _, nm := range order {
		if !done[nm] {
			out = append(out, map[string]any{"name": nm, "value": override[nm]})
		}
	}
	_ = unstructured.SetNestedSlice(gs.Object, out, "spec", "env")
}

// validProjectID rejects the dot segments "." and "..", which url.PathEscape
// leaves as they are and which would walk up a provider's API path.
func validProjectID(id string) bool {
	return id != "" && id != "." && id != ".." && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "/\\\x00\r\n")
}
