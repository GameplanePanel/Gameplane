package ws

import (
	"context"
	"fmt"
	"net/http"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// StreamAuthorized rechecks a stream's session and original resource binding.
// A dial or a wait for the next container can outlast the policy that
// admitted the request. Recheck before forwarding either direction, in
// addition to the session middleware's periodic checks on open streams.
func StreamAuthorized(ctx context.Context) bool {
	binding, bound := access.ServerFrom(ctx)
	if !bound {
		return access.RuntimeFrom(ctx) == nil && ctx.Err() == nil
	}
	user := auth.UserFromContext(ctx)
	if user == nil || binding.Revalidate == nil {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return binding.Revalidate(check, user.ID) && auth.RevalidateStreamSession(check) && check.Err() == nil
}

// streamClient resolves the same selector RBAC authorizes, then pins a client
// to this connection. Removed, unknown, or unavailable clusters never fall
// back to the home cluster. No shared handler state changes per request.
func streamClient(w http.ResponseWriter, req *http.Request, reg *kube.Registry) (*kube.Client, bool) {
	if reg == nil {
		http.Error(w, "cluster unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	id, err := scope.ResolveCluster(req, reg)
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	if bound, ok := rbac.BoundServerIdentity(req.Context()); ok && bound.Cluster != id {
		http.NotFound(w, req)
		return nil, false
	}
	k, ok := reg.Get(id)
	if !ok {
		httperr.Write(w, req, scope.ErrForbiddenCluster)
		return nil, false
	}
	if k == nil || k.Typed == nil || k.Dynamic == nil {
		http.Error(w, "cluster unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	return k, true
}

// serverPod verifies the operator's ownership chain, not just a predictable
// pod name. A stale StatefulSet or unrelated same-named pod cannot satisfy
// authorization for a newly created GameServer.
func serverPod(ctx context.Context, k *kube.Client, ns, name string) (*corev1.Pod, error) {
	return serverPodForUID(ctx, k, ns, name, "")
}

// localAgentTarget binds a new local operation before opening its transport.
// The agent independently enforces this UID on its versioned route.
func localAgentTarget(ctx context.Context, k *kube.Client, target agentTarget) (agentTarget, error) {
	if err := target.validate(); err != nil {
		return agentTarget{}, apierrors.NewBadRequest(err.Error())
	}
	if k == nil || k.Dynamic == nil {
		return agentTarget{}, apierrors.NewServiceUnavailable("cluster unavailable")
	}
	server, err := k.GetServer(ctx, target.namespace, target.name)
	if err != nil {
		return agentTarget{}, err
	}
	uid := string(server.GetUID())
	err = rbac.ValidateServerIdentity(ctx, scope.DefaultCluster, target.namespace, target.name, uid)
	if err != nil || uid == "" || server.GetDeletionTimestamp() != nil || target.uid != "" && target.uid != uid {
		return agentTarget{}, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), target.name)
	}
	target.uid = uid
	return target, nil
}

// serverPodForUID also binds ownership preflight to an earlier authorized or
// resolved GameServer identity. A legitimate replacement's ownership chain must
// not be accepted for an operation on the previous server.
func serverPodForUID(ctx context.Context, k *kube.Client, ns, name, expectedUID string) (*corev1.Pod, error) {
	gs, err := k.GetServer(ctx, ns, name)
	if err != nil {
		return nil, fmt.Errorf("get stream server: %w", err)
	}
	if bound, ok := rbac.BoundServerIdentity(ctx); ok {
		if err := rbac.ValidateServerIdentity(ctx, bound.Cluster, ns, name, string(gs.GetUID())); err != nil {
			return nil, apierrors.NewNotFound(schema.GroupResource{Group: "gameplane.local", Resource: "gameservers"}, name)
		}
	}
	if expectedUID != "" && string(gs.GetUID()) != expectedUID {
		return nil, apierrors.NewNotFound(schema.GroupResource{Group: "gameplane.local", Resource: "gameservers"}, name)
	}
	return k.ServerPod(ctx, ns, name, gs.GetUID())
}
