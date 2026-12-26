package handlers

import (
	"maps"
	"net/http"
	"reflect"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// Changing a referenced source can replace the same live template as an
// upload. Compare the transport, trust policy and the installed package's
// membership, ignoring polling cadence and unrelated package names.
func installedSourcePolicy(spec map[string]any, name string) map[string]any {
	if spec == nil {
		return nil
	}
	policy := maps.Clone(spec)
	delete(policy, "refreshInterval")
	src := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	policy["allow"] = sourceAllowsPackage(src, name)
	if oci, ok := spec["oci"].(map[string]any); ok {
		config := maps.Clone(oci)
		entries, _ := oci["modules"].([]any)
		listed := false
		for _, item := range entries {
			ref, _ := item.(map[string]any)
			if ref["name"] == name {
				listed = true
				break
			}
		}
		config["modules"] = listed
		policy["oci"] = config
	}
	return policy
}

func (h modulesHandler) allowSourceChange(w http.ResponseWriter, r *http.Request, name string, existing *unstructured.Unstructured, spec map[string]any) bool {
	// Validate new credential links after looking for installations. The
	// caller can lose primary administration while retaining source edits.
	mods, err := h.k.Dynamic.Resource(kube.GVRModule).List(r.Context(), metav1.ListOptions{})
	if h.moduleActor(w, r, err) == nil || !h.acceptSource(w, r, existing, spec) {
		return false
	}
	actor := h.moduleActor(w, r, nil)
	if actor == nil {
		return false
	}
	if canUpgradeModules(r, actor) {
		return true
	}
	var prior map[string]any
	if existing != nil {
		prior, _ = existing.Object["spec"].(map[string]any)
	}
	for i := range mods.Items {
		mod := &mods.Items[i]
		if strAt(mod, "spec", "source", "name") != name {
			continue
		}
		pkg := strAt(mod, "spec", "name")
		if !reflect.DeepEqual(installedSourcePolicy(prior, pkg), installedSourcePolicy(spec, pkg)) {
			return accountDenied(w, r)
		}
	}
	return true
}
