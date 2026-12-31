package handlers

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// A handler and the middleware must use the same policy store and clients.
func mountedAccessRuntime(ctx context.Context, reg *kube.Registry, store *db.Store) *access.Runtime {
	rt := access.RuntimeFrom(ctx)
	u := auth.UserFromContext(ctx)
	if !accessRuntimeReady(rt) || rt.Registry != reg || rt.Store != store || u == nil || u.ID <= 0 || ctx.Err() != nil {
		return nil
	}
	return rt
}

// Verify the session before performing even the first discovery lookup.
func collectionAuthorized(w http.ResponseWriter, req *http.Request, reg *kube.Registry, store *db.Store) bool {
	ctx := req.Context()
	if auth.UserFromContext(ctx) == nil {
		httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
		return false
	}
	if mountedAccessRuntime(ctx, reg, store) == nil {
		return accountDenied(w, req)
	}
	if _, err := auth.WorkloadCredentialRole(ctx, store.DB); err != nil {
		return accountDenied(w, req)
	}
	return true
}

// A listing can span many pages or workloads. Keep the identity from before
// the first read and the authority used for each visible server. Multiple
// recoveries on one server share a single final policy check.
type collectionRead struct {
	rt    *access.Runtime
	k     *kube.Client
	pin   kube.WorkloadClientPin
	id    scope.WorkloadIdentity
	seen  map[string]access.Snapshot
	stale map[string]bool
	rows  map[string]string
	// The last check of the scope failed without proof that it is gone.
	unconfirmed bool
	// Optional selector or membership check. SQL only, in the final snapshot.
	allow func(context.Context, scopeActor, db.Reader) bool
}

func beginCollection(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) *collectionRead {
	if k == nil || k.Dynamic == nil {
		return nil
	}
	return beginTypedCollection(ctx, rt, k, cl, ns)
}

// Fleet inventory can verify registration and typed resources even when
// a storage source is unavailable. Only a live reader of the verified
// scope may receive the corresponding availability issue.
func beginTypedCollection(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) *collectionRead {
	read, _ := verifyTypedCollection(ctx, rt, k, cl, ns)
	return read
}

// verifyTypedCollection also reports a namespace that is confirmed missing,
// so a caller can tell it from a cluster that did not answer.
func verifyTypedCollection(ctx context.Context, rt *access.Runtime, k *kube.Client, cl, ns string) (read *collectionRead, absent bool) {
	if !accessRuntimeReady(rt) || k == nil || k.Typed == nil {
		return nil, false
	}
	pin := rt.Registry.PinWorkloadClient(cl)
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cl, ns)
	if err != nil || pin.Client() != k || !pin.Current(rt.Registry, cl) || !id.Verified() || id.Cluster != cl || id.Namespace != ns {
		return nil, errors.Is(err, kube.ErrWorkloadNamespaceAbsent)
	}
	return pinnedCollection(rt, pin, id), false
}

// pinnedCollection requires a verified initial scope. Confirm the recorded
// policies after the final scope check and before releasing any rows.
func pinnedCollection(rt *access.Runtime, pin kube.WorkloadClientPin, id scope.WorkloadIdentity) *collectionRead {
	return &collectionRead{rt: rt, k: pin.Client(), pin: pin, id: id, seen: map[string]access.Snapshot{}, stale: map[string]bool{}, rows: map[string]string{}}
}

// Bind the row internally even for failed restores whose server identity must
// never be shown. A contradictory second projection invalidates both versions.
func (c *collectionRead) record(obj *unstructured.Unstructured, s access.Snapshot) bool {
	if c == nil {
		return true
	} // Single-object projection.
	t := s.Target
	if obj == nil || obj.GetUID() == "" || t.UID == "" || t.Cluster != c.id.Cluster || t.Namespace != c.id.Namespace ||
		t.RegistrationUID != c.id.RegistrationUID || t.NamespaceUID != c.id.NamespaceUID {
		return false
	}
	row := string(obj.GetUID())
	if old := c.rows[row]; old != "" && old != t.UID {
		c.stale[old], c.stale[t.UID] = true, true
	}
	c.rows[row] = t.UID
	if old, ok := c.seen[t.UID]; ok && !old.SameAuthority(s) {
		c.stale[t.UID] = true
	}
	c.seen[t.UID] = s
	return !c.stale[t.UID]
}

func (c *collectionRead) current(ctx context.Context) (*auth.User, bool) {
	actor := currentCollections(ctx, []*collectionRead{c})[c]
	return actor, actor != nil
}

func (c *collectionRead) confirm(ctx context.Context) *collectionRead {
	caller := auth.UserFromContext(ctx)
	if c == nil || caller == nil || caller.ID <= 0 || ctx.Err() != nil || !accessRuntimeReady(c.rt) ||
		c.pin.Client() != c.k || !c.pin.Current(c.rt.Registry, c.id.Cluster) {
		return nil
	}
	live, err := c.rt.Registry.ResolveWorkloadScope(ctx, c.id.Cluster, c.id.Namespace)
	if err != nil {
		c.unconfirmed = !confirmedGone(err, c.id.Cluster)
		return nil
	}
	if live != c.id || !c.id.Verified() {
		return nil
	}
	return c
}

func currentCollections(ctx context.Context, reads []*collectionRead) map[*collectionRead]*auth.User {
	confirmed := make([]*collectionRead, len(reads))
	for i, read := range reads {
		confirmed[i] = read.confirm(ctx)
	}
	return confirmedPolicies(ctx, confirmed)
}

// Finish all external lookups before opening one read-only snapshot. A slow
// namespace lookup can outlive a credential or a grant in an earlier scope.
// Keeping these lookups out of the transaction also lets the standalone
// registry use the same SQLite connection.
func confirmedPolicies(ctx context.Context, confirmed []*collectionRead) map[*collectionRead]*auth.User {
	caller := auth.UserFromContext(ctx)
	if caller == nil || caller.ID <= 0 || ctx.Err() != nil {
		return nil
	}
	verified := map[scope.WorkloadIdentity]bool{}
	var rt *access.Runtime
	for _, c := range confirmed {
		if c == nil {
			continue
		}
		if rt != nil && c.rt != rt {
			return nil
		}
		rt = c.rt
		for id := range workloadIdentities(c.id) {
			verified[id] = true
		}
	}
	if rt == nil {
		return nil
	}
	tx, err := beginWorkloadRead(ctx, rt.Store)
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, caller.ID, verified)
	if err != nil {
		return nil
	}
	users := make(map[*collectionRead]*auth.User, len(confirmed))
	for _, c := range confirmed {
		if c == nil {
			continue
		}
		if c.allow != nil && !c.allow(ctx, actor, tx) {
			continue
		}
		if err := c.recheckPolicy(ctx, tx, caller.ID); err != nil {
			return nil
		}
		users[c] = actor.projectWorkload(ctx, c.id, false)
	}
	if tx.Commit() != nil || ctx.Err() != nil {
		return nil
	}
	for c := range users {
		if !c.pin.Current(rt.Registry, c.id.Cluster) {
			delete(users, c)
		}
	}
	return users
}

func (c *collectionRead) recheckPolicy(ctx context.Context, q db.Reader, callerID int64) error {
	targets := make([]access.Target, 0, len(c.seen))
	for _, prior := range c.seen {
		targets = append(targets, prior.Target)
	}
	live, err := access.LoadInventoryIn(ctx, q, callerID, targets)
	if err != nil {
		return err
	}
	for _, s := range live {
		if !c.seen[s.Target.UID].SameAuthority(s) {
			c.stale[s.Target.UID] = true
		}
	}
	return nil
}

func (c *collectionRead) visible(uid string) bool {
	parent := c.rows[uid]
	return parent != "" && !c.stale[parent]
}

// A selected list can contain only individually visible servers or children.
// Unless the caller can discover the collection, missing and hidden scopes
// must have the same response, including the absence of Kubernetes metadata.
func selectedCollection(w http.ResponseWriter, req *http.Request, reg *kube.Registry, route string, personal bool) {
	ctx := req.Context()
	caller, rt := auth.UserFromContext(ctx), access.RuntimeFrom(ctx)
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	cl := scope.RequestedCluster(req)
	if !dnsLabelRE.MatchString(cl) {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return
	}
	kinds := map[string]string{"servers": "GameServerList", "backups": "BackupList", "schedules": "BackupScheduleList", "restores": "RestoreList"}
	out := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{}}
	out.SetAPIVersion(gameServerAPIVersion)
	out.SetKind(kinds[route])
	k, found := reg.Get(cl)
	if !found || !workloadClientReady(k) {
		if !caller.CanDiscoverCluster(cl) {
			writeJSON(w, out)
		} else if !found {
			httperr.Write(w, req, scope.ErrForbiddenCluster)
		} else {
			accountDenied(w, req)
		}
		return
	}
	namespaces := []string{ns}
	if personal && !req.URL.Query().Has("namespace") {
		namespaces = scope.AllowedNamespaces
	}
	type pending struct {
		read *collectionRead
		list *unstructured.UnstructuredList
		refs []access.InventoryRef
	}
	scopes := make([]pending, 0, len(namespaces))
	seen := make(map[string]bool, len(namespaces))
	for _, namespace := range namespaces {
		if seen[namespace] {
			continue
		}
		seen[namespace] = true
		read := beginCollection(ctx, rt, k, cl, namespace)
		if read == nil {
			continue
		}
		list, err := k.Dynamic.Resource(kube.GVRs[route]).Namespace(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			if live, current := read.current(ctx); current && fleetCollectionVisible(live, route, cl, namespace) {
				httperr.Write(w, req, err)
				return
			}
			continue
		}
		if list == nil {
			continue
		}
		rows := pending{read: read, list: list}
		if route == "servers" {
			rows.refs = access.ListedServers(list.Items)
			list.Items = nil
		}
		scopes = append(scopes, rows)
	}
	// A server can change owners or be recreated during discovery in another
	// namespace. Resolve only the listed identities, after all initial reads.
	reads := make([]*collectionRead, len(scopes))
	for i, rows := range scopes {
		reads[i] = rows.read
		if route == "servers" {
			projectServerRows(ctx, rows.list, rows.read, rows.refs)
		} else {
			rows.read.projectRecovery(ctx, route, rows.list)
		}
	}
	// Recheck the scope and SQL grants after the last projection. A cursor or
	// count would reveal rows outside the caller's view, even on an empty page.
	actors := currentCollections(ctx, reads)
	for _, rows := range scopes {
		live := actors[rows.read]
		if live == nil {
			continue
		}
		rows.list.Items = slices.DeleteFunc(rows.list.Items, func(obj unstructured.Unstructured) bool {
			return !rows.read.visible(string(obj.GetUID()))
		})
		if !personal && fleetCollectionVisible(live, route, cl, ns) {
			out.SetResourceVersion(rows.list.GetResourceVersion())
		}
		out.Items = append(out.Items, rows.list.Items...)
	}
	writeJSON(w, out)
}

func (c *collectionRead) projectRecovery(ctx context.Context, route string, list *unstructured.UnstructuredList) {
	actor := auth.UserFromContext(ctx).ID
	items := []unstructured.Unstructured{}
	for i := range list.Items {
		if obj, ok := projectListedRecovery(ctx, c.rt, c.k, actor, c.id.Cluster, c.id.Namespace, route, &list.Items[i], "/"+route, c); ok {
			items = append(items, *obj)
		}
	}
	list.Items = items
}
