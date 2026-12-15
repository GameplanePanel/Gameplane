package handlers

import (
	"net/http"
	"slices"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/bundlefetch/source"
)

func canReadInstallations(r *http.Request) bool {
	u := auth.UserFromContext(r.Context())
	return u == nil || rbac.InfrastructureAllowed(u, scope.RequestedCluster(r), "", "modules:installed:read", "modules:read")
}

func sourceAllowsPackage(src *unstructured.Unstructured, name string) bool {
	allow, _, err := unstructured.NestedStringSlice(src.Object, "spec", "allow")
	return err == nil && source.Allowed(name, allow)
}

// The operator selects the first matching row within a source. Use that
// same row for discovery and admission, including its own version list.
func sourcePackages(src *unstructured.Unstructured) []map[string]any {
	if src.GetDeletionTimestamp() != nil {
		return nil
	}
	observed, _, err := unstructured.NestedInt64(src.Object, "status", "observedGeneration")
	if err != nil || observed != src.GetGeneration() {
		return nil
	}
	names, explicit, err := unstructured.NestedSlice(src.Object, "spec", "oci", "modules")
	if err != nil {
		return nil
	}
	declared := make(map[string]bool, len(names))
	for _, item := range names {
		if row, ok := item.(map[string]any); ok {
			name, _ := row["name"].(string)
			declared[name] = true
		}
	}
	allow, _, err := unstructured.NestedStringSlice(src.Object, "spec", "allow")
	if err != nil {
		return nil
	}
	entries, _, _ := unstructured.NestedSlice(src.Object, "status", "modules")
	seen := map[string]bool{}
	rows := make([]map[string]any, 0, len(entries))
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := entry["name"].(string)
		if name == "" || seen[name] || explicit && !declared[name] || !source.Allowed(name, allow) {
			continue
		}
		seen[name] = true
		rows = append(rows, entry)
	}
	return rows
}

func moduleOffering(src *unstructured.Unstructured, row map[string]any) SourceRef {
	kind := strAt(src, "spec", "type")
	if kind == "" {
		kind = "oci"
	}
	versions, _, _ := unstructured.NestedStringSlice(row, "versions")
	latest, _, _ := unstructured.NestedString(row, "latestVersion")
	if !slices.Contains(versions, latest) {
		latest = ""
	}
	return SourceRef{Name: src.GetName(), Type: kind, Versions: mergeVersions(nil, versions), LatestVersion: latest}
}

func moduleDeleteOptions(obj metav1.Object) metav1.DeleteOptions {
	uid, rv := obj.GetUID(), obj.GetResourceVersion()
	return metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &rv}}
}
