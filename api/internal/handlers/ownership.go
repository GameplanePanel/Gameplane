package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Owner annotations identify the account with independent owner authority.
// Legacy collaborator annotations are retained only as review evidence.
const (
	ownerIDAnnotation           = "gameplane.local/owner-id"
	ownerAnnotation             = "gameplane.local/owner"
	transferReceiptAnnotation   = "access.gameplane.local/last-transfer"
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
	delete(ann, transferReceiptAnnotation)
	obj.SetAnnotations(ann)
}

// requireOwnerOrAdmin uses the middleware's original client and target pin
// for the exact server. A namespace wildcard cannot establish ownership.
func requireOwnerOrAdmin(w http.ResponseWriter, req *http.Request, reg *kube.Registry, k *kube.Client, ns, name string) (*unstructured.Unstructured, bool) {
	ctx := req.Context()
	b, ok := boundWorkload(req, reg, k, ns, name)
	if !ok || !isPanelSession(ctx) || b.ReadCurrent == nil || b.Revalidate == nil || !b.Snapshot.OwnerAuthority(b.Server.Gates(ctx)) {
		http.NotFound(w, req)
		return nil, false
	}
	live, ok := b.ReadCurrent(ctx)
	if !ok || live.Snapshot.UserID != b.Snapshot.UserID || targetScope(live.Server.Target) != targetScope(b.Server.Target) ||
		live.Server.Target.Name != name || live.Server.Target.UID != b.Server.Target.UID ||
		!live.Snapshot.OwnerAuthority(live.Server.Gates(ctx)) || live.Server.Object == nil {
		http.NotFound(w, req)
		return nil, false
	}
	return live.Server.Object, true
}

// currentServerBrowser repeats the bound route's permission and UID checks
// after a body read or a slow query. A valid account alone is insufficient
// if the browser session was revoked in the meantime.
func currentServerBrowser(ctx context.Context, k *kube.Client) bool {
	rt := access.RuntimeFrom(ctx)
	b, ok := access.ServerFrom(ctx)
	caller := auth.UserFromContext(ctx)
	_, mcp := auth.MCPTokenFromContext(ctx)
	if !ok || !accessRuntimeReady(rt) || caller == nil || caller.ID <= 0 || caller.ID != b.Snapshot.UserID || mcp || b.Revalidate == nil || !b.Revalidate(ctx, caller.ID) {
		return false
	}
	tx, err := rt.Store.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		return false
	}
	current, ok := rt.Registry.Get(b.Server.Target.Cluster)
	return ok && current != nil && (k == nil || current == k)
}

// ownerOnlyPatchAttempts bounds how many times an owner-only mutation
// re-reads and re-authorizes the server after a resourceVersion conflict.
const ownerOnlyPatchAttempts = 3

// Retry conflicts only after reloading the same authorized server. Both
// metadata preconditions are mandatory, including on administrative retries.
func patchServerAsOwner(w http.ResponseWriter, req *http.Request, reg *kube.Registry, k *kube.Client, obj *unstructured.Unstructured, change map[string]any, transfer *ownershipTransfer) bool {
	ctx := req.Context()
	uid, ns, name := obj.GetUID(), obj.GetNamespace(), obj.GetName()
	for attempt := 1; ; attempt++ {
		live, ok := requireOwnerOrAdmin(w, req, reg, k, ns, name)
		if !ok {
			return false
		}
		if live.GetUID() != uid || uid == "" || live.GetResourceVersion() == "" {
			http.NotFound(w, req)
			return false
		}
		if transfer != nil {
			var err error
			change, err = transfer.prepare(req, live)
			if err != nil {
				httperr.Write(w, req, err)
				return false
			}
			if change == nil {
				return true
			}
		}
		updated, dispatched, err := dispatchOwnerPatch(req, k, live, change, transfer)
		if transfer != nil {
			if !dispatched || apierrors.IsConflict(err) || apierrors.IsInvalid(err) || apierrors.IsForbidden(err) || apierrors.IsNotFound(err) {
				transfer.discard(ctx)
			} else if err == nil {
				if updated == nil || transfer.handler.finishTransfer(ctx, updated, transfer.scope, transfer.operationID) != nil {
					httperr.WriteCode(w, req, http.StatusInternalServerError, errors.New("ownership audit could not be finalized"))
					return false
				}
			}
		}
		if err == nil {
			return true
		}
		if !apierrors.IsConflict(err) || attempt >= ownerOnlyPatchAttempts {
			httperr.Write(w, req, err)
			return false
		}
	}
}

// Hold the same serialization lock as server membership and account writes
// from the final live check through the Kubernetes compare-and-swap. The
// journal is already durable, so a lost patch response remains recoverable.
// The boolean distinguishes an undispatched patch from an uncertain outcome.
func dispatchOwnerPatch(req *http.Request, k *kube.Client, obj *unstructured.Unstructured, change map[string]any, transfer *ownershipTransfer) (*unstructured.Unstructured, bool, error) {
	ctx := req.Context()
	rt := access.RuntimeFrom(ctx)
	ns, name, cl := obj.GetNamespace(), obj.GetName(), scope.RequestedCluster(req)
	hidden := apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name)
	if !accessRuntimeReady(rt) || !isPanelSession(ctx) {
		return nil, false, hidden
	}
	pin := rt.Registry.PinWorkloadClient(cl)
	b, bound := boundWorkload(req, rt.Registry, k, ns, name)
	if !bound || b.Revalidate == nil || !b.Revalidate(ctx, b.Snapshot.UserID) || pin.Client() != k || string(obj.GetUID()) != b.Server.Target.UID || obj.GetResourceVersion() == "" {
		return nil, false, hidden
	}
	body, err := json.Marshal(conditionObjectPatch(change, obj))
	if err != nil {
		return nil, false, err
	}
	tx, err := rt.Store.BeginUserManagement(ctx)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()
	live, err := rt.RefreshIn(ctx, tx, pin, b.Server.Target)
	if err != nil {
		return nil, false, hidden
	}
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		return nil, false, hidden
	}
	actor, err := access.LoadIn(ctx, tx, b.Snapshot.UserID, live.Target)
	if err != nil || !actor.OwnerAuthority(live.Gates(ctx)) {
		return nil, false, hidden
	}
	if live.Object.GetResourceVersion() != obj.GetResourceVersion() || live.Object.GetAnnotations()[ownerIDAnnotation] != obj.GetAnnotations()[ownerIDAnnotation] {
		return nil, false, apierrors.NewConflict(kube.GVRs["servers"].GroupResource(), name, db.ErrAccessConflict)
	}
	if transfer != nil && !transfer.current(ctx, tx) || !pin.Current(rt.Registry, cl) || ctx.Err() != nil {
		return nil, false, hidden
	}
	updated, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Patch(ctx, name, types.MergePatchType, body, metav1.PatchOptions{})
	return updated, true, err
}

// MountOwnership wires the server ownership and collaborator endpoints.
func MountOwnership(r chi.Router, reg *kube.Registry, store *db.Store, auditors ...*audit.Auditor) {
	h := &ownershipHandler{reg: reg, db: store, auditor: firstAuditor(auditors)}
	if h.auditor == nil && store != nil && store.DB != nil {
		h.auditor = audit.New(store)
	}
	r.Get("/servers/{name}/access/transfer-options", h.transferOptions)
	r.Post("/servers/{name}:transfer", h.transfer)
	r.Put("/servers/{name}:collaborators", h.setCollaborators)
	r.Get("/users/me/servers", h.getOwnedServers)
}

type ownershipHandler struct {
	auditor *audit.Auditor
	reg     *kube.Registry
	db      *db.Store
}

func (h *ownershipHandler) cluster(w http.ResponseWriter, req *http.Request) (*kube.Client, bool) {
	if !collectionAuthorized(w, req, h.reg, h.db) {
		return nil, false
	}
	return resolveAccessCluster(w, req, h.reg)
}

// transferOptions does not grant a directory to a server owner. Check the
// requested panel duty before reading any accounts and again at handoff.
func (h *ownershipHandler) transferOptions(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	k, ok := h.cluster(w, req)
	if !ok {
		return
	}
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	b, bound := boundWorkload(req, h.reg, k, ns, chi.URLParam(req, "name"))
	if !bound || b.ReadCurrent == nil || !b.Snapshot.OwnerAuthority(b.Server.Gates(ctx)) || !isPanelSession(ctx) {
		accountDenied(w, req)
		return
	}
	selection := recipientFilter{exclude: b.Server.Target.OwnerID}
	duty := "users:list"
	if names, exact := req.URL.Query()["username"]; exact {
		if len(names) != 1 || !identifierRE.MatchString(names[0]) {
			httperr.WriteMessage(w, req, messages.New("server.users.invalid_username", nil))
			return
		}
		duty = "users:lookup"
		selection.username = names[0]
	}
	if !panelCan(auth.UserFromContext(ctx), duty, "users:read") {
		accountDenied(w, req)
		return
	}
	out, err := eligibleRecipients(ctx, h.db, h.db.DB, selection)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	live, ok := b.ReadCurrent(ctx)
	if !ok || live.Server.Target.OwnerID != b.Server.Target.OwnerID {
		http.NotFound(w, req)
		return
	}
	actor, ok := primaryActor(w, req, h.db.DB)
	if !ok {
		return
	}
	if !panelCan(actor, duty, "users:read") {
		accountDenied(w, req)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, out)
}

type transferReq struct {
	UserID int64 `json:"userId"`
}

// transfer reassigns a server's owner annotations to another user after
// validating the target exists. The audit middleware records the actor.
func (h *ownershipHandler) transfer(w http.ResponseWriter, req *http.Request) {
	k, ok := h.cluster(w, req)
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
	req.Body = http.MaxBytesReader(w, req.Body, 1<<16)
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if body.UserID <= 0 {
		httperr.WriteMessage(w, req, messages.New("server.ownership.user_id_required", nil))
		return
	}
	if !currentServerBrowser(req.Context(), k) {
		http.NotFound(w, req)
		return
	}
	username, err := activeGrantRecipient(req.Context(), h.db, h.db.DB, body.UserID)
	if errors.Is(err, sql.ErrNoRows) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	// Validate the recipient in the review transaction and again immediately
	// before dispatch. No ownership change can skip the durable receipt.
	transfer := &ownershipTransfer{handler: h, recipient: body.UserID, username: username, operationID: rand.Text()}
	if !patchServerAsOwner(w, req, h.reg, k, obj, nil, transfer) {
		return
	}
	audit.MarkRecorded(req.Context())
	w.WriteHeader(http.StatusNoContent)
}

// setCollaborators retains the authenticated route as a tombstone for old clients.
func (h *ownershipHandler) setCollaborators(w http.ResponseWriter, req *http.Request) {
	k, ok := h.cluster(w, req)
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
	cluster, err := scope.ResolveCluster(req, h.reg)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	rbac.RetiredCollaborators(w, cluster, ns, name)
}

// getOwnedServers returns GameServers visible to the caller on the selected cluster.
func (h *ownershipHandler) getOwnedServers(w http.ResponseWriter, req *http.Request) {
	k, ok := h.cluster(w, req)
	if !ok {
		return
	}
	rt := access.RuntimeFrom(req.Context())
	out := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{}}
	out.SetAPIVersion("gameplane.local/v1alpha1")
	out.SetKind("GameServerList")
	cl := scope.RequestedCluster(req)
	type pending struct {
		read *collectionRead
		list *unstructured.UnstructuredList
	}
	scopes := make([]pending, 0, len(scope.AllowedNamespaces))
	seen := map[string]bool{}
	for _, ns := range scope.AllowedNamespaces {
		if seen[ns] {
			continue
		}
		seen[ns] = true
		read := beginCollection(req.Context(), rt, k, cl, ns)
		if read == nil {
			continue
		}
		list, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).List(req.Context(), metav1.ListOptions{})
		if err != nil {
			httperr.Write(w, req, err)
			return
		}
		if list == nil {
			continue
		}
		projectServerRows(req.Context(), list, read)
		scopes = append(scopes, pending{read, list})
	}
	for _, rows := range scopes {
		rows.read.finish(req.Context(), rows.list)
		out.Items = append(out.Items, rows.list.Items...)
	}
	writeJSON(w, out)
}
