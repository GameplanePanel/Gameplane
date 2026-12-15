package handlers

import (
	"net/http"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Retain machine-readable health fields. Free-text diagnostics may contain
// source URLs, credential details or server names from a finalizer.
func publicModuleHealth(obj *unstructured.Unstructured) {
	unstructured.RemoveNestedField(obj.Object, "status", "lastError")
	conditions, found, err := unstructured.NestedSlice(obj.Object, "status", "conditions")
	unstructured.RemoveNestedField(obj.Object, "status", "conditions")
	if !found || err != nil {
		return
	}
	projected := make([]any, 0, len(conditions))
	for _, raw := range conditions {
		condition, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		safe := map[string]any{}
		for _, field := range []string{"type", "status", "reason", "lastTransitionTime"} {
			if value, ok := condition[field].(string); ok {
				safe[field] = value
			}
		}
		if generation, ok := condition["observedGeneration"].(int64); ok {
			safe["observedGeneration"] = generation
		}
		projected = append(projected, safe)
	}
	_ = unstructured.SetNestedSlice(obj.Object, projected, "status", "conditions")
}

func publicModuleSource(src *unstructured.Unstructured) *unstructured.Unstructured {
	obj := src.DeepCopy()
	obj.SetAnnotations(nil)
	obj.SetManagedFields(nil)
	for _, backend := range []string{"oci", "git", "http"} {
		raw, _, _ := unstructured.NestedString(obj.Object, "spec", backend, "url")
		if raw == "" {
			continue
		}
		location := moduleURL(backend, raw)
		visible := location.public
		if location.private() || visible == "" {
			obj.Object["urlRedacted"] = true
		}
		if visible == "" {
			unstructured.RemoveNestedField(obj.Object, "spec", backend, "url")
			continue
		}
		_ = unstructured.SetNestedField(obj.Object, visible, "spec", backend, "url")
	}
	// The operator builds reference from the private source URL.
	if entries, ok, _ := unstructured.NestedSlice(obj.Object, "status", "modules"); ok {
		for _, entry := range entries {
			if m, ok := entry.(map[string]any); ok {
				delete(m, "reference")
			}
		}
		_ = unstructured.SetNestedSlice(obj.Object, entries, "status", "modules")
	}
	publicModuleHealth(obj)
	return obj
}

func publicInstallation(req *http.Request, mod *unstructured.Unstructured) *unstructured.Unstructured {
	u := auth.UserFromContext(req.Context())
	if u == nil {
		return mod
	}
	if u.Can("modules:read", true, scope.RequestedCluster(req), "") {
		out := mod.DeepCopy()
		out.SetAnnotations(nil)
		out.SetManagedFields(nil)
		publicModuleHealth(out)
		return out
	}
	out := &unstructured.Unstructured{Object: map[string]any{}}
	out.SetKind(mod.GetKind())
	out.SetAPIVersion(mod.GetAPIVersion())
	out.SetName(mod.GetName())
	out.SetUID(mod.GetUID())
	out.SetResourceVersion(mod.GetResourceVersion())
	for _, p := range [][]string{{"spec", "name"}, {"spec", "source", "name"}, {"spec", "version"}, {"status", "phase"}, {"status", "appliedTemplate"}, {"status", "appliedVersion"}, {"status", "appliedDigest"}, {"status", "verifiedDigest"}, {"status", "verifyPolicy"}, {"status", "previousVersion"}, {"status", "previousDigest"}} {
		copyProjection(out, mod, p)
	}
	return out
}

func (h modulesHandler) catalogSourceUID(req *http.Request, source, name, version string) string {
	src, err := h.k.Dynamic.Resource(kube.GVRModuleSource).Get(req.Context(), source, metav1.GetOptions{})
	if err != nil || src.GetDeletionTimestamp() != nil {
		return ""
	}
	for _, entry := range sourcePackages(src) {
		if entry["name"] != name {
			continue
		}
		offering := moduleOffering(src, entry)
		if version == "" {
			version = offering.LatestVersion
		}
		if version != "" && slices.Contains(offering.Versions, version) {
			return string(src.GetUID())
		}
		return ""
	}
	return ""
}
