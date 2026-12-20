package handlers

import (
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A workload decision needs both policy storage and the workload registry.
// A partial runtime cannot prove that an account or resource is in scope.
func accessRuntimeReady(rt *access.Runtime) bool {
	return rt != nil && rt.Registry != nil && rt.Store != nil && rt.Store.DB != nil
}

func workloadClientReady(k *kube.Client) bool {
	return k != nil && k.Dynamic != nil && k.Typed != nil
}

// Check the authorization dependencies before revealing whether a cluster,
// server or child record exists. A request cannot use a different registry.
func resolveAccessCluster(w http.ResponseWriter, r *http.Request, reg *kube.Registry) (*kube.Client, bool) {
	rt, user := access.RuntimeFrom(r.Context()), auth.UserFromContext(r.Context())
	if !accessRuntimeReady(rt) || rt.Registry != reg || user == nil || user.ID <= 0 || r.Context().Err() != nil {
		accountDenied(w, r)
		return nil, false
	}
	k, ok := resolveCluster(w, r, reg)
	if ok && !workloadClientReady(k) {
		accountDenied(w, r)
		return nil, false
	}
	return k, ok
}

func boundWorkload(r *http.Request, reg *kube.Registry, k *kube.Client, ns, name string) (access.Binding, bool) {
	ctx := r.Context()
	rt := access.RuntimeFrom(ctx)
	caller := auth.UserFromContext(ctx)
	b, ok := access.ServerFrom(ctx)
	t, policy := b.Server.Target, b.Snapshot.Target
	if !accessRuntimeReady(rt) || rt.Registry != reg || !workloadClientReady(k) || ctx.Err() != nil ||
		caller == nil || caller.ID <= 0 || !ok || b.Snapshot.UserID != caller.ID ||
		b.Server.Object == nil || b.Server.Object.GetNamespace() != ns || b.Server.Object.GetName() != name ||
		t.Cluster != scope.RequestedCluster(r) || t.Namespace != ns || t.Name != name || t.UID == "" ||
		t.UID != string(b.Server.Object.GetUID()) || t.RegistrationUID == "" || t.NamespaceUID == "" ||
		policy.Cluster != t.Cluster || policy.Namespace != ns || policy.Name != name || policy.UID != t.UID ||
		policy.RegistrationUID != t.RegistrationUID || policy.NamespaceUID != t.NamespaceUID {
		return access.Binding{}, false
	}
	current, ok := reg.Get(t.Cluster)
	return b, ok && current == k
}
