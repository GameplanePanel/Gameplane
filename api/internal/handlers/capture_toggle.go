package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
)

// Only controller status and its bookkeeping can change while a capture
// toggle is in progress. A newly active capture also needs a fresh review.
func sameCaptureInputs(reviewed, current *unstructured.Unstructured) bool {
	if reviewed.GetResourceVersion() == "" || current.GetResourceVersion() == "" {
		return false
	}
	if reviewed.GetResourceVersion() == current.GetResourceVersion() {
		return true
	}
	active, _, err := unstructured.NestedString(current.Object, "status", "capture", "activeCapture")
	if err != nil || active != "" && active != strAt(reviewed, "status", "capture", "activeCapture") {
		return false
	}
	return onlyServerStatusChanged(reviewed, current)
}

// onlyServerStatusChanged compares everything except status and the
// bookkeeping that Kubernetes updates on each write.
func onlyServerStatusChanged(reviewed, current *unstructured.Unstructured) bool {
	inputs := func(obj *unstructured.Unstructured) map[string]any {
		stable := obj.DeepCopy()
		delete(stable.Object, "status")
		stable.SetResourceVersion("")
		stable.SetManagedFields(nil)
		return stable.Object
	}
	return reflect.DeepEqual(inputs(reviewed), inputs(current))
}

// Keep the reviewed UID and a resourceVersion precondition on every attempt.
// Never replay a stop request or the audit event when retrying a status race.
func (h *captureHandler) patchCaptureEnabled(w http.ResponseWriter, req *http.Request, k *kube.Client, current *unstructured.Unstructured, enabled bool) (*unstructured.Unstructured, bool) {
	ctx := req.Context()
	ns, name := current.GetNamespace(), current.GetName()
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	var patched *unstructured.Unstructured
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		if current == nil {
			fresh, err := k.GetServer(ctx, ns, name)
			if err != nil {
				return err
			}
			current = fresh
		}
		if _, allowed := captureWorkloadBackend(ctx, k, current); !allowed || !captureAuthorityCurrent(ctx, k) {
			return errScopeDenied
		}
		patch := map[string]any{"spec": map[string]any{"capture": map[string]any{"enabled": enabled}}}
		data, err := json.Marshal(conditionObjectPatch(patch, current))
		if err != nil {
			return err
		}
		patched, err = servers.Patch(ctx, name, types.MergePatchType, data, metav1.PatchOptions{})
		current = nil
		return err
	})
	if err == nil {
		return patched, true
	}
	if errors.Is(err, errScopeDenied) {
		h.captureBackendDenied(w, req, name)
		return nil, false
	}
	status := http.StatusInternalServerError
	switch {
	case apierrors.IsConflict(err):
		status = http.StatusConflict
	case apierrors.IsNotFound(err):
		status = http.StatusNotFound
	case apierrors.IsForbidden(err):
		status = http.StatusForbidden
	}
	if h.auditWriteOrFail(w, req, req.Method, req.URL.Path, name, "patch_failed", status) {
		httperr.Write(w, req, err)
	}
	return nil, false
}
