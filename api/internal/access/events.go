package access

import (
	"context"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// CanViewDeletedEvent checks current policy even when the first frame for a
// UID is its deletion. Only an object from the authenticated Kubernetes watch
// may supply the deleted server's owner and template or a recovery parent.
func (rt Runtime) CanViewDeletedEvent(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, actor int64, kind string, obj *unstructured.Unstructured, op sa.Operation) bool {
	if !id.Verified() || id.Namespace == "*" || obj == nil || obj.GetNamespace() != id.Namespace || obj.GetName() == "" || obj.GetUID() == "" {
		return false
	}
	if current, ok := rt.Registry.Get(id.Cluster); !ok || current != k {
		return false
	}
	if kind != "servers" {
		if RecoveryKind(kind) == "" {
			return false
		}
		b, err := rt.ChildBinding(ctx, actor, id.Cluster, id.Namespace, kind, obj)
		return err == nil && b.Server.Target.RegistrationUID == id.RegistrationUID && b.Server.Target.NamespaceUID == id.NamespaceUID &&
			RecoveryDecision(ctx, b, kind+".view", op, nil, true).Status == Permitted
	}

	// Resolve the watch payload under the same registration and namespace
	// that opened the watch. A live server GET cannot succeed after deletion.
	current, err := rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id {
		return false
	}
	server := rt.resolveObject(ctx, k, id, obj)
	current, err = rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id {
		return false
	}
	// A terminal payload can establish this frame's identity, but must never
	// persist template suspensions based on historical server state.
	snap, err := readSnapshot(ctx, rt.Store, actor, server.Target)
	if err != nil {
		return false
	}
	gates := server.Gates(ctx)
	return snap.Decide(Request{Action: "server.view", Operation: Projection("server.view")}, gates).Status == Permitted &&
		snap.Decide(Request{Action: "server.view", Operation: op}, gates).Status == Permitted
}
