package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

// These mirror the operator's v1alpha1.AnnotationServerModuleVersion and
// AnnotationServerNotesSeen (the api module doesn't depend on the operator).
const (
	annotationServerModuleVersion = "gameplane.local/module-version"
	annotationServerNotesSeen     = "gameplane.local/module-notes-seen"
)

var errServerVersionMoved = errors.New("the server runs another module version now")

// serverModuleNotes is the notice about important release notes on a server's
// page. It names no other server and no module source.
type serverModuleNotes struct {
	Module           string `json:"module"`
	RunsVersion      string `json:"runsVersion"`
	InstalledVersion string `json:"installedVersion"`
	OfferedVersion   string `json:"offeredVersion"`
	// Done lists the notes of versions that the server already took over.
	Done []modulenotes.Release `json:"done"`
	// Ahead lists the notes of versions that the server does not run yet.
	Ahead []modulenotes.Release `json:"ahead"`
	// NotesUnreadable is true when notes that would matter here cannot be read.
	NotesUnreadable bool `json:"notesUnreadable"`
}

type serverNotesHandler struct {
	reg       *kube.Registry
	namespace string
}

// MountServerModuleNotes exposes the important release notes that concern one
// server. namespace holds the module ConfigMaps. The access middleware checks
// server.view for the read and settings.general.edit for the dismissal.
func MountServerModuleNotes(r chi.Router, reg *kube.Registry, namespace string) {
	h := serverNotesHandler{reg: reg, namespace: namespace}
	r.Get("/servers/{name}/module-notes", h.get)
	r.Post("/servers/{name}/module-notes/dismiss", h.dismiss)
}

func (h serverNotesHandler) get(w http.ResponseWriter, req *http.Request) {
	k, b, ok := podWorkload(w, req, h.reg, chi.URLParam(req, "name"))
	if !ok {
		return
	}
	out, err := h.notice(req.Context(), k, b)
	if !currentPodResponse(w, req, k, b) {
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	writeJSON(w, out)
}

func (h serverNotesHandler) notice(ctx context.Context, k *kube.Client, b access.Binding) (serverModuleNotes, error) {
	out := serverModuleNotes{Done: []modulenotes.Release{}, Ahead: []modulenotes.Release{}}
	gs := b.Server.Object
	mod, err := moduleOfTemplate(ctx, k, strAt(gs, "spec", "templateRef", "name"))
	if err != nil || mod == nil {
		return out, err
	}
	reader := notesReader{k: k, namespace: h.namespace}
	offer, err := reader.offer(ctx, strAt(mod, "spec", "source", "name"), strAt(mod, "spec", "name"))
	if err != nil {
		return out, err
	}
	runs, seen := gs.GetAnnotations()[annotationServerModuleVersion], gs.GetAnnotations()[annotationServerNotesSeen]
	out.Module, out.RunsVersion, out.InstalledVersion = strAt(mod, "spec", "name"), runs, strAt(mod, "status", "appliedVersion")
	if offer != nil {
		out.OfferedVersion = offer.LatestVersion
	}
	if !modulenotes.ValidVersion(runs) {
		// The operator did not record a version yet: nothing to compare with.
		return out, nil
	}
	if !modulenotes.ValidVersion(seen) {
		seen = runs
	}
	installed, err := reader.installed(ctx, mod, offer)
	if err != nil {
		return out, err
	}
	offered, err := reader.offered(ctx, offer)
	if err != nil {
		return out, err
	}
	taken := installed
	if modulenotes.Compare(runs, out.InstalledVersion) > 0 && offered.state == modulenotes.StateAvailable &&
		modulenotes.Compare(out.OfferedVersion, out.InstalledVersion) > 0 {
		// The module went back and the server did not: the offered notes reach
		// further towards the version that it runs.
		taken = offered
	}
	floor, ceiling, ahead := seen, out.OfferedVersion, offered
	if modulenotes.Compare(runs, floor) > 0 {
		floor = runs
	}
	if modulenotes.Compare(out.InstalledVersion, ceiling) >= 0 {
		ceiling, ahead = out.InstalledVersion, installed
	}
	out.Done = append(out.Done, modulenotes.Important(taken.log.Between(seen, runs))...)
	out.Ahead = append(out.Ahead, modulenotes.Important(ahead.log.Between(floor, ceiling))...)
	out.NotesUnreadable = modulenotes.Compare(runs, seen) > 0 && taken.unreadable() ||
		modulenotes.Compare(ceiling, floor) > 0 && ahead.unreadable()
	return out, nil
}

func (n moduleNotes) unreadable() bool {
	return n.state == modulenotes.StateInvalid || n.state == modulenotes.StateUnverified
}

// moduleOfTemplate returns the Module that installed a template, or nil when the
// template is missing or does not come from a module.
func moduleOfTemplate(ctx context.Context, k *kube.Client, name string) (*unstructured.Unstructured, error) {
	if name == "" {
		return nil, nil
	}
	tmpl, err := k.Dynamic.Resource(kube.GVRs["templates"]).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	owner := metav1.GetControllerOf(tmpl)
	if !identifiedCatalogObject(tmpl, name) || owner == nil || owner.Kind != "Module" {
		return nil, nil
	}
	mod, err := k.Dynamic.Resource(kube.GVRModule).Get(ctx, owner.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !identifiedCatalogObject(mod, owner.Name) || !localeController(tmpl, mod, "Module") {
		return nil, nil
	}
	return mod, nil
}

// dismiss settles the notes of the version that the server runs. It never covers
// notes of later versions.
func (h serverNotesHandler) dismiss(w http.ResponseWriter, req *http.Request) {
	var in struct {
		Version string `json:"version"`
	}
	if !decodeAccessRequest(w, req, &in) {
		return
	}
	if !modulenotes.ValidVersion(in.Version) {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("version is required"))
		return
	}
	k, b, ok := podWorkload(w, req, h.reg, chi.URLParam(req, "name"))
	if !ok || !currentPodResponse(w, req, k, b) {
		return
	}
	ctx, target := req.Context(), b.Server.Target
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(target.Namespace)
	// The operator writes to the same object often, so a lost race is retried.
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		gs, err := servers.Get(ctx, target.Name, metav1.GetOptions{})
		if err != nil {
			return err
		}
		if string(gs.GetUID()) != target.UID || gs.GetDeletionTimestamp() != nil {
			return apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), target.Name)
		}
		if gs.GetAnnotations()[annotationServerModuleVersion] != in.Version {
			return errServerVersionMoved
		}
		if seen := gs.GetAnnotations()[annotationServerNotesSeen]; modulenotes.ValidVersion(seen) && modulenotes.Compare(seen, in.Version) >= 0 {
			return nil
		}
		patch, err := json.Marshal(map[string]any{"metadata": map[string]any{
			"uid": gs.GetUID(), "resourceVersion": gs.GetResourceVersion(),
			"annotations": map[string]string{annotationServerNotesSeen: in.Version},
		}})
		if err != nil {
			return err
		}
		_, err = servers.Patch(ctx, target.Name, types.MergePatchType, patch, metav1.PatchOptions{})
		return err
	})
	if errors.Is(err, errServerVersionMoved) {
		httperr.WriteCode(w, req, http.StatusConflict, err)
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
