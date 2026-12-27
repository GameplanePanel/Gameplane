package access

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// reviewObjects pins names to UIDs, then projects only fresh objects. A
// controller status update is harmless. A replacement or incomplete page
// must never silently change the subjects of a pending review.
func reviewObjects(ctx context.Context, ns string, r dynamic.ResourceInterface) ([]*unstructured.Unstructured, bool) {
	const pageSize = 200
	var name string
	uids := make(map[string]types.UID)
	_, err := kube.WalkInventory(ctx, ns, pageSize, r.List, func(obj *unstructured.Unstructured) bool {
		name = obj.GetName()
		uids[name] = obj.GetUID()
		if obj.GetDeletionTimestamp() != nil {
			uids[name] = ""
		}
		return true
	})
	if err != nil || len(uids) == 0 {
		return nil, err != nil
	}
	current := func(obj *unstructured.Unstructured) bool {
		return obj != nil && obj.GetNamespace() == ns && obj.GetUID() != "" &&
			obj.GetUID() == uids[obj.GetName()] && obj.GetDeletionTimestamp() == nil
	}
	// A lone server can use the ordinary point read. Template installations
	// always use a complete second LIST, including those with no servers.
	if ns != "" && len(uids) == 1 {
		obj, err := r.Get(ctx, name, metav1.GetOptions{})
		if err != nil || !current(obj) {
			return nil, true
		}
		return []*unstructured.Unstructured{obj}, false
	}
	live := make([]*unstructured.Unstructured, 0, len(uids))
	partial := false
	_, err = kube.WalkInventory(ctx, ns, pageSize, r.List, func(obj *unstructured.Unstructured) bool {
		if current(obj) {
			live = append(live, obj)
		} else {
			partial = true
		}
		return true
	})
	if err != nil {
		return nil, true
	}
	return live, partial || len(live) != len(uids)
}

func (rt Runtime) reviewCurrent(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity) bool {
	again, err := rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	return err == nil && ctx.Err() == nil && again == id && pin.Current(rt.Registry, id.Cluster)
}

// ReviewServers returns the private input to an impact calculation, including
// servers the reviewer cannot see. Callers must verify the scope before use
// and apply each subject's own policy before projecting any visible result.
func (rt Runtime) ReviewServers(ctx context.Context, id scope.WorkloadIdentity) ([]Server, bool) {
	if rt.Registry == nil {
		return nil, true
	}
	servers, partial := rt.reviewServers(ctx, rt.Registry.PinWorkloadClient(id.Cluster), id)
	for i := range servers {
		partial = partial || servers[i].InventoryIncomplete()
	}
	return servers, partial
}

// ReviewServerViews restricts a collection review to the caller's visible
// servers. The flag covers enumeration only. Any row-specific evidence must
// be reported only after rechecking that row's final visibility.
func (rt Runtime) ReviewServerViews(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity) (map[int]Binding, bool) {
	caller := auth.UserFromContext(ctx)
	if caller == nil || caller.ID <= 0 || rt.Store == nil {
		return nil, true
	}
	servers, partial := rt.reviewServers(ctx, pin, id)
	views, err := rt.visibleInventory(ctx, pin, id, caller.ID, servers)
	return views, partial || err != nil
}

func (rt Runtime) reviewServers(ctx context.Context, pin kube.WorkloadClientPin, id scope.WorkloadIdentity) ([]Server, bool) {
	if !id.Verified() || id.Namespace == "*" || !scope.Allowed(id.Namespace) {
		return nil, true
	}
	k := pin.Client()
	if !pin.Current(rt.Registry, id.Cluster) || k.Dynamic == nil {
		return nil, true
	}
	objects, partial := reviewObjects(ctx, id.Namespace, k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(id.Namespace))
	servers := make([]Server, len(objects))
	var catalog pageTemplates
	proofs := kube.NewAccessTemplatePage(k, rt.OperatorNamespace, id.RegistrationUID)
	rt.eachInventoryRow(ctx, pin, id.Cluster, len(objects), func(i int) {
		servers[i] = catalog.resolve(ctx, k, id, objects[i], proofs)
	})
	if !rt.reviewCurrent(ctx, pin, id) {
		return nil, true
	}
	for i := range servers {
		if servers[i].Object == nil {
			return nil, true
		}
	}
	return servers, partial
}

// MatchingInstallations covers installations with no running server too.
// Share proof reads within this scan, verifying each installation separately.
func (rt Runtime) MatchingInstallations(ctx context.Context, cluster, identity string) (map[string]string, bool) {
	if rt.Registry == nil || identity == "" {
		return nil, true
	}
	pin := rt.Registry.PinWorkloadClient(cluster)
	id, err := rt.Registry.ResolveWorkloadScope(ctx, cluster, "*")
	k := pin.Client()
	if err != nil || !pin.Current(rt.Registry, cluster) || k.Dynamic == nil {
		return nil, true
	}
	templates, partial := reviewObjects(ctx, "", k.Dynamic.Resource(kube.GVRs["templates"]))
	matches := map[string]string{}
	proofs := kube.NewAccessTemplatePage(k, rt.OperatorNamespace, id.RegistrationUID)
	for _, tmpl := range templates {
		def, err := resolveInstallation(ctx, proofs, tmpl)
		if err != nil {
			partial = true
		} else if def.Identity == identity {
			matches[tmpl.GetName()] = string(tmpl.GetUID())
		}
	}
	if !rt.reviewCurrent(ctx, pin, id) {
		return nil, true
	}
	return matches, partial
}

func resolveInstallation(ctx context.Context, proofs *kube.AccessTemplatePage, tmpl *unstructured.Unstructured) (kube.AccessTemplate, error) {
	spec, _, _ := unstructured.NestedMap(tmpl.Object, "spec")
	image, path := effectiveRuntime(&unstructured.Unstructured{Object: map[string]any{}}, spec)
	return proofs.Resolve(ctx, tmpl, image, path)
}
