package access

import (
	"context"
	"sync"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// InventoryViews refreshes one LIST under the client pin and scope captured
// before enumeration. The caller checks the visible policies and scope again
// at response handoff, including after any other pages or clusters.
func (rt Runtime) InventoryViews(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, items []unstructured.Unstructured, complete bool) map[int]Binding {
	caller := auth.UserFromContext(ctx)
	if len(items) == 0 || caller == nil || caller.ID <= 0 || rt.Store == nil ||
		!id.Verified() || id.Namespace == "*" || !scope.Allowed(id.Namespace) ||
		!pin.Current(rt.Registry, id.Cluster) || pin.Client().Dynamic == nil {
		return nil
	}
	servers := rt.refreshPage(ctx, pin, id, items, complete)
	if len(servers) == 0 || ctx.Err() != nil || !pin.Current(rt.Registry, id.Cluster) {
		return nil
	}
	targets := make([]Target, len(servers))
	for i := range servers {
		targets[i] = servers[i].Target
	}
	tx, err := beginPolicyRead(ctx, rt.Store)
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := auth.WorkloadCredentialRole(ctx, tx); err != nil {
		return nil
	}
	snapshots, err := LoadInventoryIn(ctx, tx, caller.ID, targets)
	if err != nil || tx.Commit() != nil {
		return nil
	}
	// Standalone registration checks can need the same SQLite connection.
	// A replaced scope must never cause durable template suspensions.
	current, err := rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id || !pin.Current(rt.Registry, id.Cluster) {
		return nil
	}
	visible := make(map[int]Binding)
	for i, s := range snapshots {
		if servers[i].Object == nil || !pin.Current(rt.Registry, id.Cluster) || ctx.Err() != nil {
			continue
		}
		if len(s.Mismatches) > 0 && s.PersistSuspensions(ctx, rt.Store.DB) != nil {
			continue
		}
		if s.canViewServer(ctx, servers[i]) {
			visible[i] = Binding{Server: servers[i], Snapshot: s}
		}
	}
	return visible
}

// Use a second consistent LIST for a whole namespace. Only names present on
// both reads with the same UID may supply current values. An individual row
// or a partial page uses live GETs to avoid repeatedly scanning other pages.
func (rt Runtime) refreshPage(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity, items []unstructured.Unstructured, complete bool) []Server {
	k := pin.Client()
	var live map[string]*unstructured.Unstructured
	fetchMissing := true
	if complete && len(items) > 1 {
		list, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(id.Namespace).
			List(ctx, metav1.ListOptions{Limit: int64(len(items))})
		if err != nil || list == nil {
			return nil
		}
		// A concurrent addition can push a still-live UID off this page.
		remaining := list.GetRemainingItemCount()
		fetchMissing = list.GetContinue() != "" || remaining != nil && *remaining > 0
		live = make(map[string]*unstructured.Unstructured, len(list.Items))
		for i := range list.Items {
			obj := &list.Items[i]
			if _, duplicate := live[obj.GetName()]; duplicate {
				return nil
			}
			live[obj.GetName()] = obj
		}
	}
	servers := make([]Server, len(items))
	var catalog pageTemplates
	proofs := kube.NewAccessTemplatePage(k, rt.OperatorNamespace, id.RegistrationUID)
	var group sync.WaitGroup
	const workers = 4
	for worker := range min(workers, len(items)) {
		group.Go(func() {
			for i := worker; i < len(items); i += workers {
				if ctx.Err() != nil || !pin.Current(rt.Registry, id.Cluster) {
					return
				}
				row := &items[i]
				if row.GetNamespace() != id.Namespace || row.GetName() == "" || row.GetUID() == "" || row.GetDeletionTimestamp() != nil {
					continue
				}
				obj := live[row.GetName()]
				if obj == nil && fetchMissing {
					var err error
					obj, err = readLiveServer(ctx, k, id, row.GetName())
					if err != nil {
						continue
					}
				}
				if obj == nil || obj.GetNamespace() != id.Namespace || obj.GetUID() != row.GetUID() || obj.GetDeletionTimestamp() != nil {
					continue
				}
				servers[i] = resolveWithTemplate(ctx, k, id, obj, catalog.template(ctx, k, obj), proofs)
			}
		})
	}
	group.Wait()
	return servers
}

// Only the catalog object may be shared within this page. Pinned snapshots
// belong to one server UID. Runtime selectors and departure history are also
// evaluated for each object independently.
type pageTemplates struct {
	mu    sync.Mutex
	loads map[string]func() *unstructured.Unstructured
}

func (c *pageTemplates) template(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) *unstructured.Unstructured {
	load := func() *unstructured.Unstructured {
		tmpl, err := k.EffectiveGameTemplate(ctx, obj)
		if err != nil {
			return nil
		}
		return tmpl
	}
	_, pinned, err := unstructured.NestedString(obj.Object, "metadata", "annotations", kube.EffectiveTemplateRevisionAnnotation)
	if pinned || err != nil {
		return load()
	}
	name, _, err := unstructured.NestedString(obj.Object, "spec", "templateRef", "name")
	if name == "" || err != nil {
		return nil
	}
	c.mu.Lock()
	if c.loads == nil {
		c.loads = make(map[string]func() *unstructured.Unstructured)
	}
	if c.loads[name] == nil {
		c.loads[name] = sync.OnceValue(load)
	}
	lookup := c.loads[name]
	c.mu.Unlock()
	return lookup()
}
