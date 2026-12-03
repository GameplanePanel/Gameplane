package handlers

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Owner annotations record which user a GameServer belongs to. Ownership
// is informational (display + transfer + audit), and can grant per-server
// access to the owner and collaborators.
const (
	ownerIDAnnotation           = "gameplane.local/owner-id"
	ownerAnnotation             = "gameplane.local/owner"
	collaboratorsAnnotation     = "gameplane.local/collaborators"
	collaboratorNamesAnnotation = "gameplane.local/collaborator-names"
)

// stampOwner records the authenticated caller as the owner of obj. Called
// on GameServer creation; overrides any client-supplied owner annotations
// so ownership can't be spoofed. Also strips client-supplied collaborator
// annotations to prevent spoofing the collaborator list.
func stampOwner(obj *unstructured.Unstructured, req *http.Request) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		return
	}
	ann := obj.GetAnnotations()
	if ann == nil {
		ann = map[string]string{}
	}
	ann[ownerIDAnnotation] = strconv.FormatInt(u.ID, 10)
	ann[ownerAnnotation] = u.Username
	// Strip client-supplied collaborator annotations.
	delete(ann, collaboratorsAnnotation)
	delete(ann, collaboratorNamesAnnotation)
	obj.SetAnnotations(ann)
}

// requireOwnerOrAdmin admits the caller to an owner-only server operation
// (ownership transfer, collaborator edits, data wipe) only when they own
// the server or hold the admin wildcard ("*") in the target cluster and
// namespace. rbac.Middleware applies the same rule before the handler
// runs; this repeats it at the handler. It returns the live server so the
// caller can reuse it. ok=false means a response was already written.
func requireOwnerOrAdmin(w http.ResponseWriter, req *http.Request, reg *kube.Registry, k *kube.Client, ns, name string) (*unstructured.Unstructured, bool) {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return nil, false
	}
	cl, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	obj, ok := authorizedServer(w, req, k, ns, name)
	if !ok {
		return nil, false
	}
	if !u.Can("*", true, cl, ns) && !isServerOwner(obj, u.ID) {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return nil, false
	}
	return obj, true
}

// ownerOnlyPatchAttempts bounds how many times an owner-only mutation
// re-reads and re-authorizes the server after a resourceVersion conflict.
const ownerOnlyPatchAttempts = 3

// patchServerAsOwner applies the merge patch that build returns for obj,
// the server requireOwnerOrAdmin just authorized against. The patch
// carries obj's UID and resourceVersion, so the API server rejects it with 409
// Conflict if the server changed after the check read it (for example an
// ownership transfer by someone else). On a conflict it re-reads the
// server and repeats the owner-or-admin check before rebuilding the patch,
// rejecting any replacement UID even for an unbound administrator,
// so a caller who lost ownership in the meantime is refused. After
// ownerOnlyPatchAttempts conflicts the client gets 409. Objects served by
// a real API server always carry a resourceVersion; one without it (test
// fixtures) is patched unconditionally. ok=false means a response was
// already written.
func patchServerAsOwner(w http.ResponseWriter, req *http.Request, reg *kube.Registry, k *kube.Client, ns, name string,
	obj *unstructured.Unstructured, build func(obj *unstructured.Unstructured) map[string]any,
) bool {
	uid := obj.GetUID()
	for attempt := 1; ; attempt++ {
		patch := conditionObjectPatch(build(obj), obj)
		body, err := json.Marshal(patch)
		if err != nil {
			httperr.Write(w, req, err)
			return false
		}
		_, err = k.Dynamic.Resource(kube.GVRs["servers"]).
			Namespace(ns).
			Patch(req.Context(), name, types.MergePatchType, body, metav1.PatchOptions{})
		if err == nil {
			return true
		}
		if !apierrors.IsConflict(err) || attempt >= ownerOnlyPatchAttempts {
			httperr.Write(w, req, err)
			return false
		}
		var ok bool
		if obj, ok = requireOwnerOrAdmin(w, req, reg, k, ns, name); !ok {
			return false
		}
		if uid != "" && obj.GetUID() != uid {
			httperr.Write(w, req, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name))
			return false
		}
	}
}

// MountOwnership wires the server ownership and collaborator endpoints.
func MountOwnership(r chi.Router, reg *kube.Registry, store *db.Store) {
	h := &ownershipHandler{reg: reg, db: store}
	r.Post("/servers/{name}:transfer", h.transfer)
	r.Put("/servers/{name}:collaborators", h.setCollaborators)
	r.Get("/users/me/servers", h.getOwnedServers)
}

type ownershipHandler struct {
	reg *kube.Registry
	db  *db.Store
}

type transferReq struct {
	UserID int64 `json:"userId"`
}

// transfer reassigns a server's owner annotations to another user after
// validating the target exists. The audit middleware records the actor.
func (h *ownershipHandler) transfer(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveCluster(w, req, h.reg)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	obj, ok := requireOwnerOrAdmin(w, req, h.reg, k, ns, name)
	if !ok {
		return
	}
	var body transferReq
	if err := json.NewDecoder(io.LimitReader(req.Body, 1<<16)).Decode(&body); err != nil || body.UserID <= 0 {
		httperr.WriteMessage(w, req, messages.New("server.ownership.user_id_required", nil))
		return
	}
	var username string
	err := h.db.DB.QueryRowContext(req.Context(),
		`SELECT username FROM users WHERE id = ?`, body.UserID).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if !patchServerAsOwner(w, req, h.reg, k, ns, name, obj, func(*unstructured.Unstructured) map[string]any {
		return map[string]any{
			"metadata": map[string]any{
				"annotations": map[string]any{
					ownerIDAnnotation: strconv.FormatInt(body.UserID, 10),
					ownerAnnotation:   username,
				},
			},
		}
	}) {
		return
	}
	// Links minted by the previous owner must not outlive their ownership:
	// the old owner would keep the address, status and wake access. A
	// failure is logged, not surfaced: the transfer already happened.
	if prev := obj.GetAnnotations()[ownerIDAnnotation]; prev != strconv.FormatInt(body.UserID, 10) && h.db != nil {
		clusterID, _ := scope.ResolveCluster(req, h.reg) // validated by resolveCluster above
		if rerr := h.db.RevokeShareLinksForServer(req.Context(), clusterID, ns, name); rerr != nil {
			slog.Warn("revoke share links after ownership transfer", "server", name, "namespace", ns, "err", rerr)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// setCollaborators retains the authenticated route as a tombstone for old clients.
func (h *ownershipHandler) setCollaborators(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveCluster(w, req, h.reg)
	if !ok {
		return
	}
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	if _, ok := requireOwnerOrAdmin(w, req, h.reg, k, ns, name); !ok {
		return
	}
	w.Header().Set("Link", "</servers/"+name+"/access/members>; rel=\"successor-version\"")
	http.Error(w, "Collaborator assignments have been retired. Use the server access members endpoint.", http.StatusGone)
}

// getOwnedServers returns GameServers visible to the caller on the selected cluster.
func (h *ownershipHandler) getOwnedServers(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveCluster(w, req, h.reg)
	if !ok {
		return
	}
	u := auth.UserFromContext(req.Context())
	if u == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return
	}

	if rt := access.RuntimeFrom(req.Context()); rt != nil {
		out := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{}}
		out.SetAPIVersion("gameplane.local/v1alpha1")
		out.SetKind("GameServerList")
		cl := scope.RequestedCluster(req)
		for _, ns := range scope.AllowedNamespaces {
			list, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).List(req.Context(), metav1.ListOptions{})
			if err != nil {
				httperr.Write(w, req, err)
				return
			}
			for i := range list.Items {
				gateStaleAgent(&list.Items[i])
			}
			newConfigRuleCache(k).redactList(req.Context(), list)
			projectServers(req.Context(), rt, cl, ns, list)
			out.Items = append(out.Items, list.Items...)
		}
		writeJSON(w, out)
		return
	}
	// List all servers across all namespaces within the resolved cluster.
	list, err := k.Dynamic.Resource(kube.GVRs["servers"]).
		Namespace("").
		List(req.Context(), metav1.ListOptions{})
	if err != nil {
		httperr.Write(w, req, err)
		return
	}

	// Without the live access runtime this narrow adapter can verify only ownership.
	filtered := &unstructured.UnstructuredList{
		Object: list.Object,
		Items:  make([]unstructured.Unstructured, 0, len(list.Items)),
	}
	for i := range list.Items {
		ann := list.Items[i].GetAnnotations()
		if ann == nil {
			continue
		}
		// Check if caller is owner.
		if ownerIDStr := ann["gameplane.local/owner-id"]; ownerIDStr != "" {
			if ownerIDStr == strconv.FormatInt(u.ID, 10) {
				gateStaleAgent(&list.Items[i])
				filtered.Items = append(filtered.Items, list.Items[i])
				continue
			}
		}

	}

	newConfigRuleCache(k).redactList(req.Context(), filtered)
	writeJSON(w, filtered)
}
