package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type shareTarget struct {
	cluster, ns, name, uid string
	owner                  int64
	created                time.Time
	client                 *kube.Client
	server                 *unstructured.Unstructured
	store                  *db.Store
}

func ownedShareTarget(w http.ResponseWriter, r *http.Request, reg *kube.Registry, store *db.Store) (shareTarget, bool) {
	u := auth.UserFromContext(r.Context())
	if u == nil || u.ID <= 0 {
		httperr.WriteMessage(w, r, messages.New("server.common.unauthenticated", nil))
		return shareTarget{}, false
	}
	ns, ok := resolveNS(w, r)
	if !ok {
		return shareTarget{}, false
	}
	k, ok := resolveCluster(w, r, reg)
	if !ok {
		return shareTarget{}, false
	}
	name := chi.URLParam(r, "name")
	obj, ok := authorizedServer(w, r, k, ns, name)
	if !ok {
		return shareTarget{}, false
	}
	_, mcp := auth.MCPTokenFromContext(r.Context())
	_, sftp := auth.SFTPCallerFromContext(r.Context())
	if mcp || sftp || !liveShareOwner(obj, ns, name, u.ID) {
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
		return shareTarget{}, false
	}
	return shareTarget{cluster: scope.RequestedCluster(r), ns: ns, name: name, uid: string(obj.GetUID()), owner: u.ID, created: obj.GetCreationTimestamp().Time, client: k, server: obj, store: store}, true
}

func liveShareOwner(obj *unstructured.Unstructured, ns, name string, owner int64) bool {
	return obj != nil && obj.GetDeletionTimestamp() == nil && obj.GetName() == name && obj.GetNamespace() == ns && obj.GetUID() != "" && owner > 0 && isServerOwner(obj, owner)
}

func (s shareTarget) current(ctx context.Context, reg *kube.Registry) bool {
	if access.RuntimeFrom(ctx) != nil && !currentServerBrowser(ctx, s.client) {
		return false
	}
	obj, err := s.client.GetServer(ctx, s.ns, s.name)
	k, ok := reg.Get(s.cluster)
	return err == nil && ok && k == s.client && liveShareOwner(obj, s.ns, s.name, s.owner) && string(obj.GetUID()) == s.uid &&
		obj.GetAnnotations()[transferReceiptAnnotation] == s.server.GetAnnotations()[transferReceiptAnnotation] && shareTransferComplete(ctx, reg, s.store, s.cluster, obj)
}

// A committed owner patch can be awaiting audit and share revocation.
// No new or existing token may cross that interval.
func shareTransferComplete(ctx context.Context, reg *kube.Registry, store *db.Store, cl string, obj *unstructured.Unstructured) bool {
	raw, present, err := unstructured.NestedString(obj.Object, "metadata", "annotations", transferReceiptAnnotation)
	if err != nil {
		return false
	}
	if !present {
		return true
	}
	var stamp transferStamp
	if json.Unmarshal([]byte(raw), &stamp) != nil || stamp.OperationID == "" || stamp.ServerUID != string(obj.GetUID()) || !isServerOwner(obj, stamp.After) {
		return false
	}
	id, err := reg.ResolveWorkloadScope(ctx, cl, obj.GetNamespace())
	if err != nil || stamp.Scope != id || !id.Verified() {
		return false
	}
	var pending int
	return errors.Is(store.DB.QueryRowContext(ctx, "SELECT 1 FROM access_owner_transfer_journal WHERE operation_id=?", stamp.OperationID).Scan(&pending), sql.ErrNoRows)
}

// A link can be revoked or have its wake permission removed while resolving
// the server. Verify both the live owner and the token again before use.
func resolvePublicShare(w http.ResponseWriter, r *http.Request, reg *kube.Registry, store *db.Store) (db.ShareLink, *kube.Client, *unstructured.Unstructured, bool) {
	hidden := func() (db.ShareLink, *kube.Client, *unstructured.Unstructured, bool) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
		return db.ShareLink{}, nil, nil, false
	}
	token := chi.URLParam(r, "token")
	wake := r.Method == http.MethodPost
	if token == "" {
		return hidden()
	}
	ctx := r.Context()
	link, err := store.LookupShareLink(ctx, token)
	if err != nil || wake && !link.CanStart {
		return hidden()
	}
	cl := link.Cluster
	if cl == "" {
		cl = scope.DefaultCluster
	}
	k, ok := reg.Get(cl)
	if !ok || k == nil || k.Dynamic == nil {
		return hidden()
	}
	obj, err := k.GetServer(ctx, link.Namespace, link.ServerName)
	if err != nil || !liveShareOwner(obj, link.Namespace, link.ServerName, link.CreatedBy) || serverReplacedSinceLink(obj, link) || !shareTransferComplete(ctx, reg, store, cl, obj) {
		return hidden()
	}
	current, err := store.LookupShareLink(ctx, token)
	live, ok := reg.Get(cl)
	if err != nil || !ok || live != k || current.ID != link.ID || current.CreatedBy != link.CreatedBy || current.Cluster != link.Cluster ||
		current.Namespace != link.Namespace || current.ServerName != link.ServerName || current.ServerUID != link.ServerUID ||
		!current.CreatedAt.Equal(link.CreatedAt) || wake && !current.CanStart {
		return hidden()
	}
	return current, k, obj, true
}
