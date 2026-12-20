package handlers

import (
	"net/http"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// Resource handlers must consume the binding made by the authenticated
// middleware. A server name or an independently supplied owner annotation
// cannot substitute for the selected client, user, server and policy.
func resourceServer(r *http.Request, reg *kube.Registry, k *kube.Client, ns, name string) (access.Binding, bool) {
	b, ok := boundWorkload(r, reg, k, ns, name)
	return b, ok && b.ReadCurrent != nil && b.Revalidate != nil &&
		b.Server.Object.GetDeletionTimestamp() == nil &&
		recoveryIdentityMatches(r, "X-Gameplane-Server-UID", b.Server.Target.UID)
}

// ReadCurrent also verifies the initiating session and the route operation.
// Reject a stale client or malformed callback before using any returned data.
func currentResourceServer(r *http.Request, reg *kube.Registry, k *kube.Client, prior access.Binding) (access.Binding, bool) {
	t := prior.Server.Target
	live, ok := currentServerDetail(r.Context(), prior, t.Cluster, t.Namespace, t.Name)
	if !ok || !sameServerResult(live.Server.Object, t.Namespace, t.Name, t.UID) {
		return access.Binding{}, false
	}
	current := r.WithContext(access.WithBinding(r.Context(), live))
	return boundWorkload(current, reg, k, t.Namespace, t.Name)
}

func sameServerResult(obj *unstructured.Unstructured, ns, name, uid string) bool {
	return obj != nil && uid != "" && string(obj.GetUID()) == uid && obj.GetName() == name &&
		obj.GetNamespace() == ns && obj.GetDeletionTimestamp() == nil
}

// A create has no prior server binding. Resolve the assigned UID on the
// original placement and reload the caller after the write. A committed
// create keeps its receipt if the new server is no longer readable.
func (p *createScope) createdServer(r *http.Request, name string, created *unstructured.Unstructured) *unstructured.Unstructured {
	ctx := r.Context()
	rt := access.RuntimeFrom(ctx)
	if p == nil || !accessRuntimeReady(rt) || !isPanelSession(ctx) || created == nil || created.GetName() != name || !p.client.Current(rt.Registry, p.target.Cluster) {
		return nil
	}
	id := p.target
	s, err := rt.CurrentInventory(ctx, id.Cluster, id.Namespace, created)
	if err != nil || s.Target.RegistrationUID != id.RegistrationUID || s.Target.NamespaceUID != id.NamespaceUID || !p.matches(ctx) {
		return nil
	}
	snapshot, err := access.ReloadForCaller(ctx, rt.Store, auth.UserFromContext(ctx).ID, s.Target)
	view := access.Request{Action: "server.view", Operation: access.Projection("server.view")}
	if err != nil || snapshot.Decide(view, s.Gates(ctx)).Status != access.Permitted ||
		!p.client.Current(rt.Registry, id.Cluster) || ctx.Err() != nil {
		return nil
	}
	return projectCurrentServer(ctx, access.Binding{Server: s, Snapshot: snapshot})
}
