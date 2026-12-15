package rbac

import (
	"context"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type eventScopeKey struct{}

type eventScope struct {
	id       scope.WorkloadIdentity
	registry *kube.Registry
	client   *kube.Client
}

// Bind the selected registration and namespace before the stream middleware
// starts its timer. Every frame still needs its own resource authorization.
func dispatchEvents(w http.ResponseWriter, req *http.Request, next http.Handler, reg *kube.Registry) {
	ns, err := scope.Resolve(req)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	cl, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	k, ok := reg.Get(cl)
	if !ok || k == nil || k.Dynamic == nil {
		httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
		return
	}
	id, err := reg.ResolveWorkloadScope(req.Context(), cl, ns)
	pin := eventScope{id: id, registry: reg, client: k}
	if err != nil || !id.Verified() || !pin.matches(id) {
		httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
		return
	}
	next.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), eventScopeKey{}, pin)))
}

func (e eventScope) matches(id scope.WorkloadIdentity) bool {
	current, ok := e.registry.Get(e.id.Cluster)
	return ok && current == e.client && id == e.id
}

// EventScopeMatches compares a fresh watch identity to the original admission.
// A handler outside the event middleware has no additional binding.
func EventScopeMatches(ctx context.Context, id scope.WorkloadIdentity) bool {
	pin, ok := ctx.Value(eventScopeKey{}).(eventScope)
	return !ok || pin.matches(id)
}
