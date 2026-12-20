package handlers

import (
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// Catalog and custom versions are mutually exclusive representations of
// the same Version field. Only use this after validating the selection.
func setServerVersion(obj *unstructured.Unstructured, id string) error {
	unstructured.RemoveNestedField(obj.Object, "spec", "version")
	unstructured.RemoveNestedField(obj.Object, "spec", "customVersion")
	if id == "" {
		return nil
	}
	if version, loader, custom := strings.Cut(id, "+"); custom {
		return unstructured.SetNestedMap(obj.Object, map[string]any{
			"version": version, "loader": loader,
		}, "spec", "customVersion")
	}
	return unstructured.SetNestedField(obj.Object, id, "spec", "version")
}

// Validate before checking pack compatibility. A hidden selection missing
// from a projected PUT survives. An explicit replacement needs both read
// and edit rights, even when the caller also has fleet write authority.
func checkVersionDiff(r *http.Request, b access.Binding, before, after, desired *unstructured.Unstructured) bool {
	old, valid := access.SelectedVersion(before)
	next, current := access.SelectedVersion(after)
	if !valid || !current {
		return false
	}
	sel := sa.Selector{Field: "version"}
	if old != next {
		view := "settings.version.view"
		read := b.Server.Request(view, sel, access.Projection(view))
		if b.Snapshot.Decide(read, b.Server.Gates(r.Context())).Status != access.Permitted {
			if _, catalog, _ := unstructured.NestedFieldNoCopy(after.Object, "spec", "version"); catalog || next != "" {
				return false
			}
			if err := setServerVersion(desired, old); err != nil {
				return false
			}
		} else {
			change := b.Server.Request("settings.version.edit", sel, sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}"})
			if settingDecision(r, b, change, next).Status != access.Permitted {
				return false
			}
		}
	}
	for _, obj := range []*unstructured.Unstructured{before, after} {
		unstructured.RemoveNestedField(obj.Object, "spec", "version")
		unstructured.RemoveNestedField(obj.Object, "spec", "customVersion")
	}
	return true
}
