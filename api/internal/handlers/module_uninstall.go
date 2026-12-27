package handlers

import (
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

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
	return strings.Join(in, ", ")
}
