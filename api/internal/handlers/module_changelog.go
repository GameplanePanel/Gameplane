// Release notes of modules (spec 059):
//
//   - GET  /modules/{name}/update               : what an update brings
//   - POST /modules/{name}/update               : update, refused until important notes are confirmed
//   - GET  /modules/{name}/changelog            : notes up to the installed version
//   - GET  /modules/catalog/{module}/changelog  : notes of an offered module
//
// PATCH /modules/{name} never refuses because of a note: it is part of API v1.

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

// Codes of a refused module update.
const (
	codeModuleConfirmationRequired = "module_update_confirmation_required"
	codeModuleNotesChanged         = "module_notes_changed"
	codeModuleUpToDate             = "module_up_to_date"
)

// What an update does to a server that uses the module.
const (
	effectRestarts  = "restarts"
	effectNextStart = "next-start"
	effectWaits     = "waits"
)

type moduleUpdateServer struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Effect    string `json:"effect"`
}

type moduleUpdateServers struct {
	Items []moduleUpdateServer `json:"items"`
	// Hidden counts the servers that the caller may not see.
	Hidden int `json:"hidden"`
}

// moduleUpdateWindow is everything the panel shows before an update.
type moduleUpdateWindow struct {
	Module           string            `json:"module"`
	Source           string            `json:"source"`
	InstalledVersion string            `json:"installedVersion"`
	TargetVersion    string            `json:"targetVersion"`
	Follows          bool              `json:"follows"`
	Held             bool              `json:"held"`
	ChangelogState   modulenotes.State `json:"changelogState"`
	// RequiresConfirmation asks the panel to have the reader confirm.
	RequiresConfirmation bool                  `json:"requiresConfirmation"`
	NotesFingerprint     string                `json:"notesFingerprint"`
	Releases             []modulenotes.Release `json:"releases"`
	MissingVersions      []string              `json:"missingVersions"`
	Homepage             string                `json:"homepage,omitempty"`
	Servers              moduleUpdateServers   `json:"servers"`

	// refuse is the API's own rule. It is narrower than RequiresConfirmation:
	// an operator that did not index the notes yet must not block scripts.
	refuse bool
}

type moduleUpdateRefusal struct {
	Code    string              `json:"code"`
	Message string              `json:"message"`
	Update  *moduleUpdateWindow `json:"update,omitempty"`
}

type moduleUpdateRequest struct {
	Version string                    `json:"version,omitempty"`
	Confirm *moduleUpdateConfirmation `json:"confirm,omitempty"`
}

type moduleUpdateConfirmation struct {
	Version          string `json:"version"`
	NotesFingerprint string `json:"notesFingerprint"`
}

type moduleHistory struct {
	Module         string                `json:"module"`
	Version        string                `json:"version"`
	ChangelogState modulenotes.State     `json:"changelogState"`
	Releases       []modulenotes.Release `json:"releases"`
}

func (h modulesHandler) notes() notesReader { return notesReader{k: h.k, namespace: h.namespace} }

// canReadCatalog reports whether u may see what the module sources offer.
func canReadCatalog(r *http.Request, u *auth.User) bool {
	return u != nil && rbac.InfrastructureAllowed(u, scope.RequestedCluster(r), "", "modules:catalog:read", "modules:read")
}

// installedModule loads the Module of the request, or answers the request.
func (h modulesHandler) installedModule(w http.ResponseWriter, req *http.Request) *unstructured.Unstructured {
	name := chi.URLParam(req, "name")
	mod, err := h.k.Dynamic.Resource(kube.GVRModule).Get(req.Context(), name, metav1.GetOptions{})
	if h.moduleActor(w, req, err) == nil {
		return nil
	}
	if !identifiedCatalogObject(mod, name) {
		http.Error(w, "module unavailable", http.StatusConflict)
		return nil
	}
	return mod
}

// updateFloor is the version up to which the notes are settled. A module that
// follows its source can have confirmed a version before it is installed.
func updateFloor(mod *unstructured.Unstructured) string {
	applied, accepted := strAt(mod, "status", "appliedVersion"), strAt(mod, "spec", "acceptedVersion")
	if strAt(mod, "spec", "version") == "" && modulenotes.ValidVersion(accepted) && modulenotes.Compare(accepted, applied) > 0 {
		return accepted
	}
	return applied
}

// notesBlock reports whether an update of mod to target needs a confirmation.
// Only semantic versions have a range of notes between them.
func notesBlock(notes moduleNotes, important []string, floor, target string) bool {
	return modulenotes.ValidVersion(floor) && modulenotes.ValidVersion(target) &&
		modulenotes.NeedsConfirmation(notes.state, important, floor, target)
}

// updateWindow describes moving mod to target, without its servers.
func updateWindow(mod *unstructured.Unstructured, o *moduleOffer, notes moduleNotes, target string) *moduleUpdateWindow {
	applied := strAt(mod, "status", "appliedVersion")
	win := &moduleUpdateWindow{
		Module: mod.GetName(), Source: strAt(mod, "spec", "source", "name"),
		InstalledVersion: applied, TargetVersion: target,
		Follows: strAt(mod, "spec", "version") == "", Held: strAt(mod, "status", "heldUpdate", "version") != "",
		ChangelogState: notes.state, Releases: []modulenotes.Release{}, MissingVersions: []string{},
		Servers: moduleUpdateServers{Items: []moduleUpdateServer{}},
	}
	if o != nil {
		win.Homepage = o.homepage()
	}
	if modulenotes.ValidVersion(applied) && modulenotes.ValidVersion(target) {
		win.Releases = append(win.Releases, notes.log.Between(applied, target)...)
		if notes.state == modulenotes.StateAvailable {
			var offered []string
			if o != nil {
				offered = slices.DeleteFunc(slices.Clone(o.Versions), func(v string) bool { return !modulenotes.ValidVersion(v) })
			}
			win.MissingVersions = append(win.MissingVersions, notes.log.Missing(applied, target, offered)...)
		}
	}
	win.NotesFingerprint = modulenotes.Fingerprint(win.Releases)
	win.refuse = notesBlock(notes, notes.log.ImportantVersions(), updateFloor(mod), target)
	win.RequiresConfirmation = win.refuse || notes.state == modulenotes.StateUnknown && newerVersion(applied, target)
	return win
}

func (h modulesHandler) getUpdate(w http.ResponseWriter, req *http.Request) {
	mod := h.installedModule(w, req)
	if mod == nil {
		return
	}
	u := h.moduleActor(w, req, nil)
	if u == nil {
		return
	}
	if !canReadCatalog(req, u) {
		accountDenied(w, req)
		return
	}
	offer, err := h.notes().offer(req.Context(), strAt(mod, "spec", "source", "name"), strAt(mod, "spec", "name"))
	if h.moduleActor(w, req, err) == nil {
		return
	}
	if offer == nil || !newerVersion(strAt(mod, "status", "appliedVersion"), offer.LatestVersion) {
		h.refuseUpdate(w, codeModuleUpToDate, "no newer version is offered", nil)
		return
	}
	notes, err := h.notes().offered(req.Context(), offer)
	if h.moduleActor(w, req, err) == nil {
		return
	}
	win := updateWindow(mod, offer, notes, offer.LatestVersion)
	win.Servers, err = h.updateServers(req, mod)
	if u = h.moduleActor(w, req, err); u == nil {
		return
	}
	if !canReadCatalog(req, u) {
		accountDenied(w, req)
		return
	}
	writeJSON(w, win)
}

// refuseUpdate answers 409. The caller's rights were checked again after the
// last read that win contains.
func (h modulesHandler) refuseUpdate(w http.ResponseWriter, code, message string, win *moduleUpdateWindow) {
	writeJSONStatus(w, http.StatusConflict, moduleUpdateRefusal{Code: code, Message: message, Update: win})
}

// update moves a module to a version. Unlike PATCH, it refuses to pass an
// important or unreadable release note that the request does not confirm.
func (h modulesHandler) update(w http.ResponseWriter, req *http.Request) {
	var in moduleUpdateRequest
	if !decodeAccessRequest(w, req, &in) {
		return
	}
	if in.Version == "" && in.Confirm == nil || in.Confirm != nil && (in.Confirm.Version == "" || in.Confirm.NotesFingerprint == "") {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("version, or a complete confirmation, is required"))
		return
	}
	mod := h.installedModule(w, req)
	if mod == nil {
		return
	}
	target := in.Version
	if target == "" {
		if strAt(mod, "spec", "version") != "" {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("version is required: this module has a fixed version"))
			return
		}
		target = in.Confirm.Version
		if !modulenotes.ValidVersion(target) {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("the version to confirm must be a semantic version"))
			return
		}
	}
	source, name := strAt(mod, "spec", "source", "name"), strAt(mod, "spec", "name")
	sourceUID, ok := h.installationSource(w, req, source, name, target)
	if !ok {
		return
	}
	offer, err := h.notes().offer(req.Context(), source, name)
	if h.moduleActor(w, req, err) == nil {
		return
	}
	notes, err := h.notes().offered(req.Context(), offer)
	if h.moduleActor(w, req, err) == nil {
		return
	}
	win := updateWindow(mod, offer, notes, target)
	code, message := in.refusal(win)
	if code == "" && in.Version == "" && !offer.offers(target) {
		// The notes that were shown say nothing about a version that may come.
		code, message = codeModuleNotesChanged, "the module source does not offer this version"
	}
	if code != "" {
		win.Servers, err = h.updateServers(req, mod)
		if h.moduleActor(w, req, err) != nil {
			h.refuseUpdate(w, code, message, win)
		}
		return
	}
	if in.Confirm != nil && !h.recordConfirmation(w, req, win) {
		return
	}
	spec := map[string]any{"version": target}
	if in.Version == "" {
		spec = map[string]any{"acceptedVersion": target}
	}
	h.patchModule(w, req, mod, sourceUID, spec, nil)
}

// refusal returns why the update in win cannot start with this request, or "".
func (in moduleUpdateRequest) refusal(win *moduleUpdateWindow) (code, message string) {
	installed, target := win.InstalledVersion, win.TargetVersion
	if in.Confirm != nil && (target == installed || in.Version == "" && !newerVersion(installed, target)) {
		return codeModuleUpToDate, "this version is already installed"
	}
	if in.Confirm == nil {
		if win.refuse {
			return codeModuleConfirmationRequired, "the release notes on the way to this version must be confirmed first"
		}
		return "", ""
	}
	if in.Confirm.Version != target || in.Confirm.NotesFingerprint != win.NotesFingerprint {
		return codeModuleNotesChanged, "the version or its release notes changed since they were shown"
	}
	return "", ""
}

// recordConfirmation writes the audit entry of a confirmed update. The update
// must not start without it.
func (h modulesHandler) recordConfirmation(w http.ResponseWriter, req *http.Request, win *moduleUpdateWindow) bool {
	err := errors.New("no audit log is configured")
	if h.auditor != nil {
		err = h.auditor.WriteSync(req.Context(), req.Method, req.URL.Path, audit.ModuleUpdateConfirmation{
			Module: win.Module, Source: win.Source, From: win.InstalledVersion, To: win.TargetVersion, Notes: win.NotesFingerprint,
		}.Target(), "", http.StatusOK)
	}
	if err != nil {
		httperr.WriteCode(w, req, http.StatusInternalServerError, err)
		return false
	}
	return h.moduleActor(w, req, nil) != nil
}

// patchModule changes spec fields of the exact Module that was read, and
// answers with the result. importantNotes is added to the answer when set.
func (h modulesHandler) patchModule(w http.ResponseWriter, req *http.Request, current *unstructured.Unstructured, sourceUID string, spec map[string]any, importantNotes []modulenotes.Release) {
	metadata := map[string]any{"uid": current.GetUID(), "resourceVersion": current.GetResourceVersion()}
	if sourceUID != "" {
		metadata["annotations"] = map[string]any{"gameplane.local/approved-source-uid": sourceUID}
	}
	body, err := json.Marshal(map[string]any{"metadata": metadata, "spec": spec})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	updated, err := h.k.Dynamic.Resource(kube.GVRModule).Patch(
		req.Context(), current.GetName(), types.MergePatchType, body, metav1.PatchOptions{},
	)
	u := h.moduleActor(w, req, err)
	if u == nil {
		return
	}
	out := publicInstallation(req, u, updated)
	if len(importantNotes) == 0 {
		writeJSON(w, out)
		return
	}
	fields := make(map[string]any, len(out.Object)+1)
	for k, v := range out.Object {
		fields[k] = v
	}
	fields["importantNotes"] = importantNotes
	writeJSON(w, fields)
}

// passedNotes returns the important notes between the installed version of mod
// and target. It only informs, so a failed read never stops the change.
func (h modulesHandler) passedNotes(ctx context.Context, mod *unstructured.Unstructured, target string) []modulenotes.Release {
	applied := strAt(mod, "status", "appliedVersion")
	if applied == "" {
		return nil
	}
	offer, err := h.notes().offer(ctx, strAt(mod, "spec", "source", "name"), strAt(mod, "spec", "name"))
	if err != nil || offer == nil {
		return nil
	}
	if target == "" {
		target = offer.LatestVersion
	}
	if !modulenotes.ValidVersion(applied) || !modulenotes.ValidVersion(target) || !newerVersion(applied, target) {
		return nil
	}
	notes, err := h.notes().offered(ctx, offer)
	if err != nil {
		slog.Warn("release notes not read", "module", mod.GetName(), "err", err)
		return nil
	}
	return modulenotes.Important(notes.log.Between(applied, target))
}

// updateServers lists the servers that use the template of mod. Servers that
// the caller may not see are only counted.
func (h modulesHandler) updateServers(req *http.Request, mod *unstructured.Unstructured) (moduleUpdateServers, error) {
	out := moduleUpdateServers{Items: []moduleUpdateServer{}}
	template := strAt(mod, "status", "appliedTemplate")
	if template == "" {
		template = mod.GetName()
	}
	ctx := req.Context()
	list, err := h.k.Dynamic.Resource(kube.GVRs["servers"]).List(ctx, metav1.ListOptions{})
	if err != nil {
		return out, err
	}
	rt, u, cl := access.RuntimeFrom(ctx), auth.UserFromContext(ctx), scope.RequestedCluster(req)
	reads := map[string]*collectionRead{}
	uids := map[string][]string{}
	shown := map[string][]moduleUpdateServer{}
	total := 0
	for i := range list.Items {
		gs := &list.Items[i]
		if strAt(gs, "spec", "templateRef", "name") != template {
			continue
		}
		total++
		ns := gs.GetNamespace()
		read, known := reads[ns]
		if !known {
			read = beginCollection(ctx, rt, h.k, cl, ns)
			reads[ns] = read
		}
		if read == nil || u == nil {
			continue
		}
		b, visible := evaluateServer(ctx, rt, u.ID, cl, ns, gs)
		if !visible || !read.record(gs, b.Snapshot) {
			continue
		}
		uids[ns] = append(uids[ns], string(gs.GetUID()))
		shown[ns] = append(shown[ns], moduleUpdateServer{Namespace: ns, Name: gs.GetName(), Effect: updateEffect(gs)})
	}
	for ns, read := range reads {
		if read == nil || len(shown[ns]) == 0 {
			continue
		}
		// The rights can have changed while the list was built.
		if _, ok := read.current(ctx); !ok {
			continue
		}
		for i, server := range shown[ns] {
			if read.visible(uids[ns][i]) {
				out.Items = append(out.Items, server)
			}
		}
	}
	slices.SortFunc(out.Items, func(a, b moduleUpdateServer) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	out.Hidden = total - len(out.Items)
	return out, nil
}

// updateEffect tells when gs takes over a new version of its template.
func updateEffect(gs *unstructured.Unstructured) string {
	if strAt(gs, "spec", "templateRollout", "policy") == "OnRequest" {
		return effectWaits
	}
	switch strAt(gs, "status", "phase") {
	case "Stopping", "Stopped", "Suspended":
		return effectNextStart
	default:
		return effectRestarts
	}
}

// historyUpTo returns the notes up to version. Without a version nothing is
// installed or offered yet, so there is no history.
func historyUpTo(notes moduleNotes, module, version string) moduleHistory {
	out := moduleHistory{Module: module, Version: version, ChangelogState: notes.state, Releases: []modulenotes.Release{}}
	if version == "" {
		return out
	}
	for _, r := range notes.log.Releases {
		if !modulenotes.ValidVersion(version) || modulenotes.Compare(r.Version, version) <= 0 {
			out.Releases = append(out.Releases, r)
		}
	}
	return out
}

func (h modulesHandler) installedChangelog(w http.ResponseWriter, req *http.Request) {
	mod := h.installedModule(w, req)
	if mod == nil {
		return
	}
	offer, err := h.notes().offer(req.Context(), strAt(mod, "spec", "source", "name"), strAt(mod, "spec", "name"))
	if h.moduleActor(w, req, err) == nil {
		return
	}
	notes, err := h.notes().installed(req.Context(), mod, offer)
	if h.moduleActor(w, req, err) == nil {
		return
	}
	writeJSON(w, historyUpTo(notes, mod.GetName(), strAt(mod, "status", "appliedVersion")))
}

func (h modulesHandler) catalogChangelog(w http.ResponseWriter, req *http.Request) {
	module, source := chi.URLParam(req, "module"), req.URL.Query().Get("source")
	sources, err := h.k.Dynamic.Resource(kube.GVRModuleSource).List(req.Context(), metav1.ListOptions{})
	if h.moduleActor(w, req, err) == nil {
		return
	}
	var offers []*moduleOffer
	for i := range sources.Items {
		if source != "" && sources.Items[i].GetName() != source {
			continue
		}
		if o := offerIn(&sources.Items[i], module); o != nil {
			offers = append(offers, o)
		}
	}
	switch len(offers) {
	case 0:
		httperr.WriteCode(w, req, http.StatusNotFound, errors.New("no source offers this module"))
		return
	case 1:
	default:
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("several sources offer this module: name one with source"))
		return
	}
	notes, err := h.notes().offered(req.Context(), offers[0])
	if h.moduleActor(w, req, err) == nil {
		return
	}
	writeJSON(w, historyUpTo(notes, module, offers[0].LatestVersion))
}
