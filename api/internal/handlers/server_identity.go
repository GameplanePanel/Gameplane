package handlers

import (
	"encoding/json"
	"net/http"
	"reflect"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// onlyAgentHeartbeatChanged recognizes the agent's periodic status patch.
// Require a newer observation and compare the entire remaining server,
// including owner, labels, spec, lifecycle and capture status. Kubernetes
// advances resourceVersion and updates managedFields on the status write.
func onlyAgentHeartbeatChanged(reviewed, current *unstructured.Unstructured) bool {
	if reviewed == nil || reviewed.GetDeletionTimestamp() != nil ||
		!sameServerResult(current, reviewed.GetNamespace(), reviewed.GetName(), string(reviewed.GetUID())) ||
		reviewed.GetResourceVersion() == "" || current.GetResourceVersion() == "" ||
		reviewed.GetResourceVersion() == current.GetResourceVersion() {
		return false
	}
	before, valid := agentObservation(reviewed)
	next, ok := agentObservation(current)
	return valid && ok && next.After(before) && reflect.DeepEqual(withoutHeartbeat(reviewed), withoutHeartbeat(current))
}

// The first heartbeat may arrive after the reviewed GET. Reserve the zero
// time for an absent observation and refuse a malformed or zero timestamp.
func agentObservation(obj *unstructured.Unstructured) (time.Time, bool) {
	raw, found, err := unstructured.NestedString(obj.Object, "status", "agent", "lastHeartbeat")
	if err != nil || !found {
		return time.Time{}, err == nil
	}
	observed, err := time.Parse(time.RFC3339, raw)
	return observed, err == nil && observed.After(time.Time{})
}

func withoutHeartbeat(obj *unstructured.Unstructured) map[string]any {
	view := obj.DeepCopy()
	view.SetResourceVersion("")
	view.SetManagedFields(nil)
	unstructured.RemoveNestedField(view.Object, "status", "agent")
	if status, ok := view.Object["status"].(map[string]any); ok && len(status) == 0 {
		delete(view.Object, "status")
	}
	return view.Object
}

// Bind lifecycle reads and writes to the target that passed middleware.
// A missing UID or resource version cannot support a conditional write.
func authorizedServer(w http.ResponseWriter, req *http.Request, k *kube.Client, ns, name string) (*unstructured.Unstructured, bool) {
	rt := access.RuntimeFrom(req.Context())
	if !accessRuntimeReady(rt) {
		return nil, accountDenied(w, req)
	}
	b, ok := boundWorkload(req, rt.Registry, k, ns, name)
	if !ok || b.Revalidate == nil {
		return nil, accountDenied(w, req)
	}
	obj, err := k.GetServer(req.Context(), ns, name)
	if err != nil {
		httperr.Write(w, req, err)
		return nil, false
	}
	if !sameServerResult(obj, ns, name, b.Server.Target.UID) || obj.GetResourceVersion() == "" {
		httperr.Write(w, req, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name))
		return nil, false
	}
	return obj, true
}

// conditionObjectPatch pins a merge patch to the object that was checked.
// Kubernetes rejects a changed resourceVersion or an immutable UID mismatch.
// The caller verifies that both preconditions are available.
func conditionObjectPatch(patch map[string]any, obj metav1.Object) map[string]any {
	md, _ := patch["metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{}
		patch["metadata"] = md
	}
	if uid := obj.GetUID(); uid != "" {
		md["uid"] = string(uid)
	}
	if rv := obj.GetResourceVersion(); rv != "" {
		md["resourceVersion"] = rv
	}
	return patch
}

func canConditionServer(obj *unstructured.Unstructured) bool {
	return obj != nil && obj.GetUID() != "" && obj.GetResourceVersion() != "" && obj.GetDeletionTimestamp() == nil
}

// patchAuthorizedServer does not retry conflicts: a fresh request must pass
// authorization again before acting on a newer server snapshot.
func patchAuthorizedServer(w http.ResponseWriter, req *http.Request, k *kube.Client, obj *unstructured.Unstructured, patch map[string]any) bool {
	if !canConditionServer(obj) {
		return accountDenied(w, req)
	}
	if err := patchServerVersion(req, k, obj, patch); err != nil {
		httperr.Write(w, req, err)
		return false
	}
	return true
}

func patchServerVersion(req *http.Request, k *kube.Client, obj *unstructured.Unstructured, patch map[string]any) error {
	body, err := json.Marshal(conditionObjectPatch(patch, obj))
	if err != nil {
		return err
	}
	_, err = k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(obj.GetNamespace()).
		Patch(req.Context(), obj.GetName(), types.MergePatchType, body, metav1.PatchOptions{})
	return err
}

func objectDeletePreconditions(obj metav1.Object) *metav1.Preconditions {
	p := &metav1.Preconditions{}
	if uid := obj.GetUID(); uid != "" {
		p.UID = &uid
	}
	if rv := obj.GetResourceVersion(); rv != "" {
		p.ResourceVersion = &rv
	}
	return p
}
