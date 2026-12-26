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
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// StreamAuthorized rechecks a stream's session and original resource binding.
// A dial or a wait for the next container can outlast the policy that
// admitted the request. Recheck before forwarding either direction, in
// addition to the session middleware's periodic checks on open streams.
func StreamAuthorized(ctx context.Context) bool {
	binding, _, ok := streamBinding(ctx)
	if !ok {
		return false
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return binding.Revalidate(check, binding.Snapshot.UserID) && auth.RevalidateStreamSession(check) && check.Err() == nil
}

// streamBinding checks admission without reloading policy. Callers use it
// before resolving any backend, then revalidate at handoff.
func streamBinding(ctx context.Context) (access.Binding, *access.Runtime, bool) {
	binding, bound := access.ServerFrom(ctx)
	rt := access.RuntimeFrom(ctx)
	user := auth.UserFromContext(ctx)
	t := binding.Server.Target
	ok := bound && ctx.Err() == nil && rt != nil && rt.Store != nil && rt.Registry != nil &&
		user != nil && user.ID > 0 && user.ID == binding.Snapshot.UserID && binding.Revalidate != nil &&
		t.Cluster != "" && t.RegistrationUID != "" && t.Namespace != "" && t.NamespaceUID != "" && t.Name != "" && t.UID != ""
	return binding, rt, ok
}

// Use the workload client captured at admission. A removed registration,
// different registry or replaced client cannot switch an open stream.
func streamClient(w http.ResponseWriter, req *http.Request, reg *kube.Registry) (*kube.Client, bool) {
	k := rbac.LogClient(req)
	if k == nil || access.RuntimeFrom(req.Context()).Registry != reg || !StreamAuthorized(req.Context()) {
		http.Error(w, "stream access changed", http.StatusForbidden)
		return nil, false
	}
	if k.Typed == nil || k.Dynamic == nil {
		http.Error(w, "cluster unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	return k, true
}

// serverPod verifies the operator's ownership chain, not just a predictable
// pod name. A stale StatefulSet or unrelated same-named pod cannot satisfy
// authorization for a newly created GameServer.
func serverPod(ctx context.Context, k *kube.Client, ns, name string) (*corev1.Pod, error) {
	b, ok := access.ServerFrom(ctx)
	if !ok || b.Server.Target.UID == "" {
		return nil, rbac.ErrServerIdentityChanged
	}
	return serverPodForUID(ctx, k, ns, name, b.Server.Target.UID)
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
