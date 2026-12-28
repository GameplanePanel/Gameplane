package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type shareTarget struct {
	cluster, ns, name, uid string
	owner                  int64
	created                time.Time
	server                 *unstructured.Unstructured
	rt                     *access.Runtime
	prior                  access.Target
	pin                    kube.WorkloadClientPin
}

func ownedShareTarget(w http.ResponseWriter, r *http.Request, reg *kube.Registry, store *db.Store) (shareTarget, bool) {
	w.Header().Set("Cache-Control", "no-store")
	if !collectionAuthorized(w, r, reg, store) {
		return shareTarget{}, false
	}
	ctx := r.Context()
	if !isPanelSession(ctx) {
		accountDenied(w, r)
		return shareTarget{}, false
	}
	ns, ok := resolveNS(w, r)
	if !ok {
		return shareTarget{}, false
	}
	k, ok := resolveAccessCluster(w, r, reg)
	if !ok {
		return shareTarget{}, false
	}
	name := chi.URLParam(r, "name")
	b, ok := boundWorkload(r, reg, k, ns, name)
	if !ok || b.ReadCurrent == nil {
		httperr.WriteMessage(w, r, messages.New("server.not_found", nil))
		return shareTarget{}, false
	}
	owner := auth.UserFromContext(ctx).ID
	obj := b.Server.Object
	if !liveShareOwner(obj, ns, name, owner) || !b.Snapshot.OwnerAuthority(b.Server.Gates(ctx)) {
		httperr.WriteMessage(w, r, messages.New("server.forbidden", nil))
		return shareTarget{}, false
	}
	t := b.Server.Target
	pin := reg.PinWorkloadClient(t.Cluster)
	live, ok := b.ReadCurrent(ctx)
	if !ok || pin.Client() != k || !pin.Current(reg, t.Cluster) ||
		!liveShareOwner(live.Server.Object, ns, name, owner) ||
		live.Server.Object.GetAnnotations()[transferReceiptAnnotation] != obj.GetAnnotations()[transferReceiptAnnotation] {
		httperr.WriteMessage(w, r, messages.New("server.not_found", nil))
		return shareTarget{}, false
	}
	return shareTarget{
		cluster: t.Cluster, ns: ns, name: name, uid: t.UID, owner: owner,
		created: obj.GetCreationTimestamp().Time, server: obj, rt: access.RuntimeFrom(ctx), prior: t, pin: pin,
	}, true
}

func liveShareOwner(obj *unstructured.Unstructured, ns, name string, owner int64) bool {
	return obj != nil && obj.GetDeletionTimestamp() == nil && obj.GetName() == name && obj.GetNamespace() == ns && obj.GetUID() != "" && owner > 0 && isServerOwner(obj, owner)
}

// Reject the same ambiguous legacy rows on direct edits as on public reads
// and listing. Transfer and deletion cleanup can still retire those rows.
func (s shareTarget) issued(ctx context.Context, tx *sql.Tx, id string) bool {
	var link db.ShareLink
	var created string
	if err := tx.QueryRowContext(ctx, `SELECT created_by,server_uid,created_at FROM share_links
		WHERE id=? AND cluster=? AND namespace=? AND server_name=?`, id, s.cluster, s.ns, s.name).
		Scan(&link.CreatedBy, &link.ServerUID, &created); err != nil || link.CreatedBy != s.owner {
		return false
	}
	var err error
	link.CreatedAt, err = time.Parse(time.RFC3339, created)
	return err == nil && !serverReplacedSinceLink(s.server, link)
}

func (s shareTarget) authorizedIn(ctx context.Context, tx *sql.Tx) bool {
	live, err := s.rt.RefreshIn(ctx, tx, s.pin, s.prior)
	if err != nil || !liveShareOwner(live.Object, s.ns, s.name, s.owner) ||
		live.Object.GetAnnotations()[transferReceiptAnnotation] != s.server.GetAnnotations()[transferReceiptAnnotation] ||
		!shareTransferComplete(ctx, tx, targetScope(live.Target), live.Object) {
		return false
	}
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		return false
	}
	policy, err := access.LoadIn(ctx, tx, s.owner, live.Target)
	return err == nil && policy.OwnerAuthority(live.Gates(ctx)) && s.pin.Current(s.rt.Registry, s.cluster) && ctx.Err() == nil
}

func (s shareTarget) current(ctx context.Context) bool {
	tx, err := s.rt.Store.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	defer func() { _ = tx.Rollback() }()
	return s.authorizedIn(ctx, tx)
}

// Serialize with transfers and account changes. A replacement or failed
// recheck rolls back the link itself before a token can leave the panel.
func (s shareTarget) mutate(ctx context.Context, write func(context.Context, *sql.Tx) error) error {
	tx, err := s.rt.Store.BeginUserManagement(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if !s.authorizedIn(ctx, tx) {
		return db.ErrShareLinkNotFound
	}
	if err := write(ctx, tx); err != nil {
		return err
	}
	if !s.authorizedIn(ctx, tx) {
		return db.ErrShareLinkNotFound
	}
	return tx.Commit()
}

// A committed owner patch can be awaiting audit and share revocation.
// No new or existing token may cross that interval.
func shareTransferComplete(ctx context.Context, q db.Reader, id scope.WorkloadIdentity, obj *unstructured.Unstructured) bool {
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
	if stamp.Scope != id || !id.Verified() {
		return false
	}
	var pending int
	return errors.Is(q.QueryRowContext(ctx, "SELECT 1 FROM access_owner_transfer_journal WHERE operation_id=?", stamp.OperationID).Scan(&pending), sql.ErrNoRows)
}

type publicShare struct {
	link   db.ShareLink
	client *kube.Client
	server *unstructured.Unstructured
	view   sharePublicResp
}

func hidePublicShare(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
}

// Resolve the token as a personal credential. Browser cookies on the public
// request never contribute permissions, even for a primary panel admin.
func resolvePublicShare(w http.ResponseWriter, r *http.Request, rt *access.Runtime) (publicShare, bool) {
	hidden := func() (publicShare, bool) {
		hidePublicShare(w)
		return publicShare{}, false
	}
	token := chi.URLParam(r, "token")
	wake := r.Method == http.MethodPost
	if token == "" || !accessRuntimeReady(rt) {
		return hidden()
	}
	ctx := r.Context()
	link, err := rt.Store.LookupShareLink(ctx, token)
	if err != nil || wake && !link.CanStart {
		return hidden()
	}
	cl := link.Cluster
	if cl == "" {
		cl = scope.DefaultCluster
	}
	if rt.LocalOnly && cl != rt.Registry.DefaultID() {
		return hidden()
	}
	var result publicShare
	if !wake {
		result.view.InstanceName = installationDisplayName(ctx, rt.Store)
	}
	pin := rt.Registry.PinWorkloadClient(cl)
	server, balancer, ok := liveShareServer(ctx, rt, pin, cl, link, !wake)
	if !ok {
		return hidden()
	}
	current, policy, ok := currentSharePolicy(ctx, rt.Store, token, link, server.Target)
	if !ok || !pin.Current(rt.Registry, cl) || ctx.Err() != nil {
		return hidden()
	}
	obj := server.Object
	gates := server.Gates(ctx)
	gates.Credential = func(req access.Request) bool {
		switch req.Action {
		case "server.view", "players.count", "settings.general.view", "settings.networking.view", "settings.lifecycle.view":
			return true
		case "power.wake":
			return current.CanStart
		}
		return false
	}
	if !policy.OwnerAuthority(gates) {
		return hidden()
	}
	can := func(action, field string) bool {
		req := server.Request(action, sa.Selector{Field: field}, access.Projection(action))
		return policy.Decide(req, gates).Status == access.Permitted
	}
	// A 409 or a changing canStart flag must not disclose a hidden manual
	// stop. The link grants only an idle wake, never power.start.
	showStop := can("settings.lifecycle.view", "suspend")
	canWake := showStop && obj.GetResourceVersion() != "" && can("power.wake", "")
	if wake && !canWake {
		return hidden()
	}
	if showStop {
		stopped, _, err := unstructured.NestedBool(obj.Object, "spec", "suspend")
		if err != nil {
			return hidden()
		}
		result.view.ManuallyStopped = stopped
		result.view.CanStart = canWake && !stopped
	}
	result.link, result.client, result.server = current, pin.Client(), obj
	if !wake {
		result.project(can, balancer)
	}
	return result, true
}

// Template and Service lookups can race an owner, registration or status
// change. A view ignores a status change between its reads: the operator and
// the agent write status at any time and that moves no permission. Any other
// change gets one fresh read, but never follow another UID or transfer
// receipt. Wake patches use the final UID and version.
func liveShareServer(ctx context.Context, rt *access.Runtime, pin kube.WorkloadClientPin, cl string, link db.ShareLink, readAddress bool) (access.Server, *corev1.Service, bool) {
	var prior access.Server
	for attempt := 0; attempt < 2; attempt++ {
		server, err := rt.Resolve(ctx, cl, link.Namespace, link.ServerName)
		obj := server.Object
		if err != nil || !pin.Current(rt.Registry, cl) || link.CreatedBy <= 0 || server.Target.OwnerID != link.CreatedBy ||
			serverReplacedSinceLink(obj, link) || !shareTransferComplete(ctx, rt.Store.DB, targetScope(server.Target), obj) {
			break
		}
		receipt := obj.GetAnnotations()[transferReceiptAnnotation]
		if prior.Object != nil && (prior.Target.RegistrationUID != server.Target.RegistrationUID ||
			prior.Target.NamespaceUID != server.Target.NamespaceUID || prior.Target.UID != server.Target.UID ||
			prior.Object.GetAnnotations()[transferReceiptAnnotation] != receipt) {
			break
		}
		var balancer *corev1.Service
		if readAddress {
			balancer = shareLoadBalancer(ctx, pin.Client(), obj)
		}
		live, err := pin.Client().GetServer(ctx, link.Namespace, link.ServerName)
		if err != nil || !liveShareOwner(live, link.Namespace, link.ServerName, link.CreatedBy) ||
			live.GetUID() != obj.GetUID() || live.GetAnnotations()[transferReceiptAnnotation] != receipt {
			break
		}
		if live.GetResourceVersion() == obj.GetResourceVersion() || readAddress && onlyServerStatusChanged(obj, live) {
			id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, link.Namespace)
			return server, balancer, err == nil && id.RegistrationUID == server.Target.RegistrationUID &&
				id.NamespaceUID == server.Target.NamespaceUID && pin.Current(rt.Registry, cl)
		}
		prior = server
	}
	return access.Server{}, nil, false
}

// Read both sides of the delegation after Kubernetes I/O. A policy-only
// change (Block, suspension, pending setup, cutover fence) leaves the token
// intact, so lifting the restriction can restore an otherwise valid link.
func currentSharePolicy(ctx context.Context, store *db.Store, token string, link db.ShareLink, target access.Target) (db.ShareLink, access.Snapshot, bool) {
	opts := &sql.TxOptions{ReadOnly: true}
	if store.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := store.DB.BeginTx(ctx, opts)
	if err != nil {
		return db.ShareLink{}, access.Snapshot{}, false
	}
	defer func() { _ = tx.Rollback() }()
	current, err := db.LookupShareLinkIn(ctx, tx, token)
	if err != nil || current.ID != link.ID || current.CreatedBy != link.CreatedBy || current.Cluster != link.Cluster ||
		current.Namespace != link.Namespace || current.ServerName != link.ServerName || current.ServerUID != link.ServerUID ||
		!current.CreatedAt.Equal(link.CreatedAt) {
		return db.ShareLink{}, access.Snapshot{}, false
	}
	policy, err := access.LoadIn(ctx, tx, current.CreatedBy, target)
	if err != nil || tx.Commit() != nil {
		return db.ShareLink{}, access.Snapshot{}, false
	}
	return current, policy, current.ExpiresAt == nil || time.Now().Before(*current.ExpiresAt)
}
