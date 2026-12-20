package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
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

// requireOwnerOrAdmin admits the caller to an owner-only server operation
// after the server middleware checked its policy, including Blocks. The
// standalone adapter retains the namespace wildcard check for legacy mounts.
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
	admin := u.Can("*", true, cl, ns)
	if access.RuntimeFrom(req.Context()) != nil {
		b, bound := access.ServerFrom(req.Context())
		admin = bound && b.Snapshot.PrimaryAdmin
	}
	_, mcp := auth.MCPTokenFromContext(req.Context())
	_, sftp := auth.SFTPCallerFromContext(req.Context())
	if mcp || sftp || !admin && !isServerOwner(obj, u.ID) {
		httperr.WriteMessage(w, req, messages.New("server.forbidden", nil))
		return nil, false
	}
	return obj, true
}

// currentServerBrowser repeats the bound route's permission and UID checks
// after a body read or a slow query. A valid account alone is insufficient
// if the browser session was revoked in the meantime.
func currentServerBrowser(ctx context.Context, k *kube.Client) bool {
	rt := access.RuntimeFrom(ctx)
	b, ok := access.ServerFrom(ctx)
	caller := auth.UserFromContext(ctx)
	_, mcp := auth.MCPTokenFromContext(ctx)
	if !ok || rt == nil || rt.Store == nil || rt.Registry == nil || caller == nil || mcp || b.Revalidate == nil || !b.Revalidate(ctx, caller.ID) {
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
	obj *unstructured.Unstructured, build func(obj *unstructured.Unstructured) (map[string]any, error),
	result func(context.Context, *unstructured.Unstructured, error),
) bool {
	uid := obj.GetUID()
	for attempt := 1; ; attempt++ {
		if access.RuntimeFrom(req.Context()) != nil && !currentServerBrowser(req.Context(), k) {
			httperr.Write(w, req, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name))
			return false
		}
		change, err := build(obj)
		if err != nil {
			httperr.Write(w, req, err)
			return false
		}
		if change == nil {
			return true
		}
		patch := conditionObjectPatch(change, obj)
		body, err := json.Marshal(patch)
		if err != nil {
			httperr.Write(w, req, err)
			return false
		}
		// Preparing a transfer can journal a receipt after the initial
		// check. If it lost authorization, cancel that undispatched receipt
		// just as for an absent server returned by the Kubernetes API.
		if result != nil && access.RuntimeFrom(req.Context()) != nil && !currentServerBrowser(req.Context(), k) {
			hidden := apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name)
			result(req.Context(), nil, hidden)
			httperr.Write(w, req, hidden)
			return false
		}
		updated, err := k.Dynamic.Resource(kube.GVRs["servers"]).
			Namespace(ns).
			Patch(req.Context(), name, types.MergePatchType, body, metav1.PatchOptions{})
		if result != nil {
			result(req.Context(), updated, err)
		}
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
func MountOwnership(r chi.Router, reg *kube.Registry, store *db.Store, auditors ...*audit.Auditor) {
	h := &ownershipHandler{reg: reg, db: store, auditor: firstAuditor(auditors)}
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

// transferOptions does not grant a directory to a server owner. Check the
// requested panel duty before reading any accounts and again at handoff.
func (h *ownershipHandler) transferOptions(w http.ResponseWriter, req *http.Request) {
	ctx := req.Context()
	b, bound := access.ServerFrom(ctx)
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
	req.Body = http.MaxBytesReader(w, req.Body, 1<<16)
	if !decodeAccessRequest(w, req, &body) {
		return
	}
	if body.UserID <= 0 {
		httperr.WriteMessage(w, req, messages.New("server.ownership.user_id_required", nil))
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
	operationID := rand.Text()
	var previous string
	var target scope.WorkloadIdentity
	var updated *unstructured.Unstructured
	if !patchServerAsOwner(w, req, h.reg, k, ns, name, obj, func(live *unstructured.Unstructured) (map[string]any, error) {
		previous = live.GetAnnotations()[ownerIDAnnotation]
		annotations := map[string]any{ownerIDAnnotation: strconv.FormatInt(body.UserID, 10), ownerAnnotation: username}
		if h.auditor != nil {
			receipt, id, err := h.reviewTransfer(req, live, body.UserID, operationID)
			if err != nil {
				return nil, err
			}
			if receipt == "" {
				return nil, nil
			}
			annotations[transferReceiptAnnotation] = receipt
			target = id
		}
		return map[string]any{
			"metadata": map[string]any{
				"annotations": annotations,
			},
		}, nil
	}, func(ctx context.Context, obj *unstructured.Unstructured, patchErr error) {
		updated = obj
		if h.auditor != nil && (apierrors.IsConflict(patchErr) || apierrors.IsInvalid(patchErr) || apierrors.IsForbidden(patchErr) || apierrors.IsNotFound(patchErr)) {
			if _, err := h.db.DB.ExecContext(ctx, "DELETE FROM access_owner_transfer_journal WHERE operation_id=?", operationID); err != nil {
				slog.Warn("retain uncommitted ownership review", "operation", operationID, "err", err)
			}
		}
	}) {
		return
	}
	// Production retires the prior owner's links with the transfer receipt.
	// Legacy mounts have no journal. Check the same server and current owner
	// before cleanup in case a second transfer finished while patching.
	if h.auditor == nil && previous != strconv.FormatInt(body.UserID, 10) && h.db != nil {
		live, readErr := k.GetServer(req.Context(), ns, name)
		if readErr != nil || !liveShareOwner(live, ns, name, body.UserID) || live.GetUID() != obj.GetUID() {
			slog.Warn("cannot verify ownership transfer for share cleanup", "server", name, "namespace", ns)
		} else if rerr := h.db.RevokeTransferredServerShares(req.Context(), scope.RequestedCluster(req), ns, name, string(obj.GetUID()), obj.GetCreationTimestamp().Time, body.UserID); rerr != nil {
			slog.Warn("revoke share links after ownership transfer", "server", name, "namespace", ns, "err", rerr)
		}
	}
	if h.auditor != nil {
		if updated != nil {
			if err := h.finishTransfer(req.Context(), updated, target, operationID); err != nil {
				httperr.WriteCode(w, req, http.StatusInternalServerError, errors.New("ownership audit could not be finalized"))
				return
			}
		}
		audit.MarkRecorded(req.Context())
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
	cluster, err := scope.ResolveCluster(req, h.reg)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	rbac.RetiredCollaborators(w, cluster, ns, name)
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
			projectServerRows(req.Context(), rt, cl, ns, list, read)
			scopes = append(scopes, pending{read, list})
		}
		for _, rows := range scopes {
			rows.read.finish(req.Context(), rows.list)
			out.Items = append(out.Items, rows.list.Items...)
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
