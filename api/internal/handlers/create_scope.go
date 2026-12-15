package handlers

import (
	"context"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Resolve the requested namespace before reading any server or recovery
// proposal. Neither a new registration nor a new namespace of the same name
// can inherit the selection while the caller is still sending the body.
type createScope struct {
	client kube.WorkloadClientPin
	target scope.WorkloadIdentity
}

func pinCreateScope(r *http.Request, reg *kube.Registry, k *kube.Client, ns string) (*createScope, bool) {
	rt := access.RuntimeFrom(r.Context())
	if rt == nil {
		return nil, true
	}
	cl := scope.RequestedCluster(r)
	if reg == nil || rt.Registry != reg || k == nil || k.Dynamic == nil {
		return nil, false
	}
	pin := reg.PinWorkloadClient(cl)
	id, err := reg.ResolveWorkloadScope(r.Context(), cl, ns)
	if err != nil || !id.Verified() || id.Namespace != ns || id.Cluster != cl || pin.Client() != k || !pin.Current(reg, cl) {
		return nil, false
	}
	return &createScope{client: pin, target: id}, true
}

func (p *createScope) matches(ctx context.Context) bool {
	rt := access.RuntimeFrom(ctx)
	if p == nil {
		return rt == nil
	}
	if rt == nil || !p.client.Current(rt.Registry, p.target.Cluster) {
		return false
	}
	id, err := rt.Registry.ResolveWorkloadScope(ctx, p.target.Cluster, p.target.Namespace)
	return err == nil && id == p.target && p.client.Current(rt.Registry, p.target.Cluster) && ctx.Err() == nil
}
