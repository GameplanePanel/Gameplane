package handlers

import (
	"encoding/json"
	"net/http"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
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

// A caller's version precondition must never be advanced on its behalf.
// Only a plain server DELETE with placement selectors can be reconsidered,
// after reloading both the original caller's authority and the target.
func serverAfterDeleteConflict(r *http.Request, reg *kube.Registry, k *kube.Client, prior access.Binding, reviewed *unstructured.Unstructured) (*unstructured.Unstructured, bool) {
	if r.ContentLength != 0 || len(r.Header.Values("If-Match")) != 0 || len(r.Header.Values("If-Unmodified-Since")) != 0 {
		return nil, false
	}
	for key := range r.URL.Query() {
		if key != "cluster" && key != "namespace" {
			return nil, false
		}
	}
	live, ok := currentResourceServer(r, reg, k, prior)
	if !ok || !live.Snapshot.OwnerAuthority(live.Server.Gates(r.Context())) ||
		!onlyAgentHeartbeatChanged(reviewed, live.Server.Object) {
		return nil, false
	}
	return live.Server.Object, true
}

// Both provisioning and cloning create a new owner and server identity.
// Authorizing the proposal does not authorize reading the result.
func (p *createScope) commitServer(w http.ResponseWriter, r *http.Request, auditor *audit.Auditor, obj *unstructured.Unstructured, status int) {
	k := p.client.Client()
	ctx := r.Context()
	name := obj.GetName()
	reason := securityChangeReason(ctx, k, obj, nil)
	if !writeSecurityChange(w, r, auditor, k, obj, nil, reason, status) {
		return
	}
	if obj.GetNamespace() != p.target.Namespace || !p.matches(ctx) {
		if reason != "" {
			writeSecuritySaveFailed(r, auditor, name, messages.New("server.security.forbidden", nil))
		}
		http.Error(w, "placement unavailable", http.StatusForbidden)
		return
	}
	created, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(p.target.Namespace).Create(ctx, obj, metav1.CreateOptions{})
	if err != nil {
		if reason != "" {
			writeSecuritySaveFailed(r, auditor, name, err)
		}
		httperr.Write(w, r, err)
		return
	}
	projected := p.createdServer(r, name, created)
	if projected != nil {
		w.Header().Set("Content-Type", "application/json")
	}
	w.WriteHeader(status)
	if projected != nil {
		_ = json.NewEncoder(w).Encode(projected)
	}
}

// A committed write keeps its success status even when the new server is
// no longer readable. Never return a replacement at the same name.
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
