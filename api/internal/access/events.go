package access

import (
	"context"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// EventServer finds a live server whose events the actor may receive. During
// revalidation try the last match first to avoid listing the whole namespace
// on every tick. Its name is only a hint, never an authorization decision.
func (rt Runtime) EventServer(ctx context.Context, actor int64, id scope.WorkloadIdentity, previous string) string {
	if !id.Verified() || id.Namespace == "*" || rt.Store == nil || rt.Registry == nil {
		return ""
	}
	if previous != "" {
		server, err := rt.Resolve(ctx, id.Cluster, id.Namespace, previous)
		if err == nil && server.Target.RegistrationUID == id.RegistrationUID && server.Target.NamespaceUID == id.NamespaceUID {
			if snap, err := Load(ctx, rt.Store, actor, server.Target); err == nil && snap.canViewEvent(ctx, server) {
				return previous
			}
		}
	}
	target := rt.findVisibleServer(ctx, actor, id.Cluster, id.Namespace, Snapshot.canViewEvent)
	if target.RegistrationUID != id.RegistrationUID || target.NamespaceUID != id.NamespaceUID {
		return ""
	}
	return target.Name
}

func (s Snapshot) canViewEvent(ctx context.Context, server Server) bool {
	// An inventory grant can supply the HTTP prerequisite for a separate
	// recovery event grant. It never grants SSE status updates by itself.
	if !s.canViewServer(ctx, server) {
		return false
	}
	op := sa.Operation{Transport: "SSE", Name: "GET /events"}
	if s.Decide(Request{Action: "server.view", Operation: op}, server.Gates(ctx)).Status == Permitted {
		return true
	}
	for _, action := range []string{"backups.view", "restores.view", "schedules.view"} {
		if RecoveryDecision(ctx, Binding{Snapshot: s, Server: server}, action, op, nil, true).Status == Permitted {
			return true
		}
	}
	return false
}

// DeletedEventSnapshot checks current policy even when the first frame for a
// UID is its deletion. Only an object from the authenticated Kubernetes watch
// may supply the deleted server's owner and template or a recovery parent.
func (rt Runtime) DeletedEventSnapshot(ctx context.Context, k *kube.Client, id scope.WorkloadIdentity, actor int64, kind string, obj *unstructured.Unstructured, op sa.Operation) (Snapshot, bool) {
	if !id.Verified() || id.Namespace == "*" || rt.Registry == nil || rt.Store == nil || k == nil || obj == nil || obj.GetNamespace() != id.Namespace || obj.GetName() == "" || obj.GetUID() == "" {
		return Snapshot{}, false
	}
	if current, ok := rt.Registry.Get(id.Cluster); !ok || current != k {
		return Snapshot{}, false
	}
	if kind != "servers" {
		if RecoveryKind(kind) == "" {
			return Snapshot{}, false
		}
		b, err := rt.ChildBinding(ctx, actor, id.Cluster, id.Namespace, kind, obj)
		return b.Snapshot, err == nil && b.Server.Target.RegistrationUID == id.RegistrationUID && b.Server.Target.NamespaceUID == id.NamespaceUID &&
			RecoveryDecision(ctx, b, kind+".view", op, nil, true).Status == Permitted
	}

	// Resolve the watch payload under the same registration and namespace
	// that opened the watch. A live server GET cannot succeed after deletion.
	current, err := rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id {
		return Snapshot{}, false
	}
	server := rt.resolveObject(ctx, k, id, obj)
	current, err = rt.Registry.ResolveWorkloadScope(ctx, id.Cluster, id.Namespace)
	if err != nil || current != id {
		return Snapshot{}, false
	}
	// A terminal payload can establish this frame's identity, but must never
	// persist template suspensions based on historical server state.
	snap, err := readSnapshot(ctx, rt.Store, actor, server.Target)
	if err != nil {
		return Snapshot{}, false
	}
	gates := server.Gates(ctx)
	return snap, snap.Decide(Request{Action: "server.view", Operation: Projection("server.view")}, gates).Status == Permitted &&
		snap.Decide(Request{Action: "server.view", Operation: op}, gates).Status == Permitted
}
