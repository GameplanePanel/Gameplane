package access

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// InventoryRef keeps only the original identity while a fleet read advances
// through the remaining pages. Never return fields from that first snapshot.
type InventoryRef struct {
	namespace, name string
	uid             types.UID
}

// ListedServer records a listed server's identity for verification. Missing
// or terminating servers have no usable reference.
func ListedServer(obj *unstructured.Unstructured) InventoryRef {
	if obj == nil || obj.GetDeletionTimestamp() != nil {
		return InventoryRef{}
	}
	return InventoryRef{obj.GetNamespace(), obj.GetName(), obj.GetUID()}
}

var (
	errInventoryRead = errors.New("inventory verification failed")
	// ErrInventoryLimit indicates that the inventory cannot be verified
	// within the configured page size and page count.
	ErrInventoryLimit = errors.New("inventory verification limit reached")
)

// ListedServers lets callers discard the raw objects while they enumerate
// other namespaces. Keep the order so the verified rows match their inputs.
func ListedServers(items []unstructured.Unstructured) []InventoryRef {
	refs := make([]InventoryRef, len(items))
	for i := range items {
		refs[i] = ListedServer(&items[i])
	}
	return refs
}

// InventoryViews supports the single-list API. A caller with only a slice of
// the collection cannot assume that a fresh LIST starts at the same place.
func (rt Runtime) InventoryViews(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, refs []InventoryRef, complete bool) map[int]Binding {
	var scan inventoryScan
	if complete {
		scan.pageSize = len(refs)
	}
	views, _ := rt.inventory(ctx, pin, id, refs, scan)
	return views
}

// FleetInventoryViews verifies a bounded prefix against an independent,
// paginated snapshot. A failed read is distinct from an authorization filter.
// The caller must recheck policy and scope before returning visible rows.
func (rt Runtime) FleetInventoryViews(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, refs []InventoryRef, pageSize, maxPages int) (map[int]Binding, error) {
	if pageSize <= 0 || maxPages <= 0 {
		return nil, ErrInventoryLimit
	}
	return rt.inventory(ctx, pin, id, refs, inventoryScan{pageSize: pageSize, maxPages: maxPages})
}

type inventoryScan struct {
	pageSize int
	maxPages int // Zero permits point reads for an incomplete single-list request.
}

func (rt Runtime) inventory(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, refs []InventoryRef, scan inventoryScan) (map[int]Binding, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	caller := auth.UserFromContext(ctx)
	if caller == nil || caller.ID <= 0 || rt.Store == nil ||
		!id.Verified() || id.Namespace == "*" || !scope.Allowed(id.Namespace) ||
		!pin.Current(rt.Registry, id.Cluster) || pin.Client().Dynamic == nil {
		return nil, errInventoryRead
	}
	servers, readErr := rt.refreshPage(ctx, pin, id, refs, scan)
	views, err := rt.visibleInventory(ctx, pin, id, caller.ID, servers)
	if err != nil {
		return views, err
	}
	return views, readErr
}

func (rt Runtime) visibleInventory(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, actor int64, servers []Server) (map[int]Binding, error) {
	if len(servers) == 0 {
		return nil, nil
	}
	var readErr error
	if ctx.Err() != nil || !pin.Current(rt.Registry, id.Cluster) {
		return nil, errInventoryRead
	}
	indices := make([]int, 0, len(servers))
	targets := make([]Target, 0, len(servers))
	for i := range servers {
		if servers[i].Object != nil {
			indices = append(indices, i)
			targets = append(targets, servers[i].Target)
		}
	}
	tx, err := beginPolicyRead(ctx, rt.Store)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		return nil, err
	}
	snapshots, err := LoadInventoryIn(ctx, tx, actor, targets)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// Standalone registration checks can need the same SQLite connection.
	// A replaced scope must never cause durable template suspensions.
	current, err := rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id || !pin.Current(rt.Registry, id.Cluster) {
		return nil, errInventoryRead
	}
	visible := make(map[int]Binding)
	for j, s := range snapshots {
		if !pin.Current(rt.Registry, id.Cluster) || ctx.Err() != nil {
			return nil, errInventoryRead
		}
		i := indices[j]
		if len(s.Mismatches) > 0 {
			if err := s.PersistSuspensions(ctx, rt.Store.DB); err != nil {
				readErr = err
				continue
			}
		}
		if s.canViewServer(ctx, servers[i]) {
			visible[i] = Binding{Server: servers[i], Snapshot: s}
		}
	}
	return visible, readErr
}

// Follow only this scan's continuation tokens. Concurrent insertions can
// move a wanted name across a page boundary; matching the UID happens below.
func (scan inventoryScan) current(ctx context.Context, k *kube.Client, ns string, refs []InventoryRef) (map[string]*unstructured.Unstructured, bool, error) {
	if scan.pageSize == 0 || len(refs) == 1 {
		return nil, true, nil
	}
	wanted := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref.namespace == ns && ref.name != "" && ref.uid != "" {
			wanted[ref.name] = true
		}
	}
	live := make(map[string]*unstructured.Unstructured, len(wanted))
	opts := metav1.ListOptions{Limit: int64(scan.pageSize)}
	seen := map[string]bool{}
	for page := 1; ; page++ {
		list, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).List(ctx, opts)
		if err != nil {
			return live, false, err
		}
		if list == nil {
			return live, false, errInventoryRead
		}
		if scan.maxPages != 0 && len(list.Items) > scan.pageSize {
			return live, false, ErrInventoryLimit
		}
		for i := range list.Items {
			obj := &list.Items[i]
			name := obj.GetName()
			if !wanted[name] || obj.GetNamespace() != ns {
				continue
			}
			if live[name] != nil {
				return nil, false, errInventoryRead
			}
			live[name] = obj
		}
		next, remaining := list.GetContinue(), list.GetRemainingItemCount()
		if scan.maxPages == 0 {
			return live, next != "" || remaining != nil && *remaining > 0, nil
		}
		if next == "" {
			if remaining != nil && *remaining != 0 {
				return live, false, ErrInventoryLimit
			}
			return live, false, nil
		}
		if len(live) == len(wanted) {
			return live, false, nil
		}
		if seen[next] || page >= scan.maxPages {
			return live, false, ErrInventoryLimit
		}
		seen[next] = true
		opts.Continue = next
	}
}

// InventoryIncomplete reports missing template evidence for this row. Fleet
// responses may report the failure only while the caller can see the server.
func (s Server) InventoryIncomplete() bool {
	return s.templateErr != nil
}

// Only a live list can rule out a direct assignment or ownership before
// the template reads. A positive result never replaces the final decision.
func (rt Runtime) inventoryCandidates(ctx context.Context, id scope.WorkloadIdentity, live map[string]*unstructured.Unstructured) (map[string]bool, error) {
	caller := auth.UserFromContext(ctx)
	if len(live) == 0 || caller == nil || caller.Can("servers:read", true, id.Cluster, id.Namespace) {
		return nil, nil
	}
	items := make([]unstructured.Unstructured, 0, len(live))
	for _, obj := range live {
		items = append(items, *obj)
	}
	return rt.discoveryCandidates(ctx, caller.ID, id, items)
}

func (rt Runtime) refreshPage(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, refs []InventoryRef, scan inventoryScan) ([]Server, error) {
	k := pin.Client()
	live, fetchMissing, readErr := scan.current(ctx, k, id.Namespace, refs)
	if len(live) == 0 && !fetchMissing {
		return nil, readErr
	}
	candidates, candidateErr := rt.inventoryCandidates(ctx, id, live)
	if candidateErr != nil {
		return nil, candidateErr
	}
	servers := make([]Server, len(refs))
	// Give the live credential, SQL policy and scope checks time to finish
	// even when pinned ConfigMaps are slow. Only template evidence uses
	// this shorter deadline. The parent still controls all authorization.
	evidence := ctx
	if deadline, ok := ctx.Deadline(); ok && scan.maxPages > 0 {
		var cancel context.CancelFunc
		reserve := min(time.Second, time.Until(deadline)/4)
		evidence, cancel = context.WithDeadline(ctx, deadline.Add(-reserve))
		defer cancel()
	}
	var catalog pageTemplates
	proofs := kube.NewAccessTemplatePage(k, rt.OperatorNamespace, id.RegistrationUID)
	var failure sync.Once
	rt.eachInventoryRow(ctx, pin, id.Cluster, len(refs), func(i int) {
		row := refs[i]
		if row.namespace != id.Namespace || row.name == "" || row.uid == "" {
			return
		}
		obj := live[row.name]
		if obj != nil && candidates != nil && !candidates[string(row.uid)] {
			return
		}
		if obj == nil && fetchMissing {
			var err error
			obj, err = readLiveServer(ctx, k, id, row.name)
			if err != nil {
				if !apierrors.IsNotFound(err) {
					failure.Do(func() { readErr = err })
				}
				return
			}
		}
		if obj == nil || obj.GetNamespace() != id.Namespace || obj.GetUID() != row.uid || obj.GetDeletionTimestamp() != nil {
			return
		}
		server := catalog.resolve(evidence, k, id, obj, proofs)
		// Only the fleet scan reports missing evidence to the caller.
		if scan.maxPages > 0 && server.snapshotMissing && serverGone(evidence, k, id, row) {
			return
		}
		servers[i] = server
	})
	return servers, readErr
}

// Deleting a server also removes its template snapshot. A row listed just
// before that has no evidence left, but nothing is unavailable.
// Any doubt keeps the row and its warning.
func serverGone(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, row InventoryRef) bool {
	obj, err := readLiveServer(ctx, k, id, row.name)
	if err != nil {
		return apierrors.IsNotFound(err)
	}
	return obj.GetUID() != row.uid
}

// Bound concurrent reads of private snapshots and per-server history.
func (rt Runtime) eachInventoryRow(ctx context.Context, pin kube.WorkloadClientPin, cluster string, count int, visit func(int)) {
	const workers = 4
	var group sync.WaitGroup
	for worker := range min(workers, count) {
		group.Go(func() {
			for i := worker; i < count; i += workers {
				if ctx.Err() != nil || !pin.Current(rt.Registry, cluster) {
					return
				}
				visit(i)
			}
		})
	}
	group.Wait()
}

func (c *pageTemplates) resolve(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, obj *unstructured.Unstructured, proofs *kube.AccessTemplatePage) Server {
	tmpl, err := c.template(ctx, k, obj)
	if err != nil {
		tmpl = nil
	}
	server, complete := resolveWithTemplate(ctx, k, id, obj, tmpl, proofs)
	server.template = tmpl
	if err != nil || !complete {
		server.templateErr = errInventoryRead
	}
	if apierrors.IsNotFound(err) {
		_, server.snapshotMissing = obj.GetAnnotations()[kube.EffectiveTemplateRevisionAnnotation]
	}
	return server
}

// Only the catalog object may be shared within this page. Pinned snapshots
// belong to one server UID. Runtime selectors and departure history are also
// evaluated for each object independently.
type pageTemplates struct {
	mu    sync.Mutex
	loads map[string]func() (*unstructured.Unstructured, error)
}

func (c *pageTemplates) template(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	load := func() (*unstructured.Unstructured, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return k.EffectiveGameTemplate(ctx, obj)
	}
	_, pinned, err := unstructured.NestedString(obj.Object, "metadata", "annotations", kube.EffectiveTemplateRevisionAnnotation)
	if pinned || err != nil {
		return load()
	}
	name, _, err := unstructured.NestedString(obj.Object, "spec", "templateRef", "name")
	if name == "" || err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.loads == nil {
		c.loads = make(map[string]func() (*unstructured.Unstructured, error))
	}
	if c.loads[name] == nil {
		c.loads[name] = sync.OnceValues(load)
	}
	lookup := c.loads[name]
	c.mu.Unlock()
	return lookup()
}
