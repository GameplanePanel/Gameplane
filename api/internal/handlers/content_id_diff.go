package handlers

import (
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func contentIDsDiff(r *http.Request, b access.Binding, before, after, desired *unstructured.Unstructured) bool {
	old, had, e1 := unstructured.NestedMap(before.Object, "spec", "mods")
	next, has, e2 := unstructured.NestedMap(after.Object, "spec", "mods")
	if e1 != nil || e2 != nil {
		return false
	}
	if reflect.DeepEqual(old, next) {
		return true
	}
	if had && !has && b.Snapshot.Decide(access.Request{Action: "content.view", Operation: access.Projection("content.view")}, b.Server.Gates(r.Context())).Status != access.Permitted {
		if err := unstructured.SetNestedMap(desired.Object, old, "spec", "mods"); err != nil {
			return false
		}
	} else {
		if !declaresIDList(b.Server.ContentTemplate()) || !validIDList(old) || !validIDList(next) {
			return false
		}
		if !permitModIDs(r, b, readModIDs(before), readModIDs(after), sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}"}) {
			return false
		}
	}
	unstructured.RemoveNestedField(before.Object, "spec", "mods")
	unstructured.RemoveNestedField(after.Object, "spec", "mods")
	return true
}

func validIDList(mods map[string]any) bool {
	if len(mods) == 0 {
		return true
	}
	ids, ok := mods["ids"].([]any)
	if !ok || len(mods) != 1 || len(ids) > modIDListMaxItems {
		return false
	}
	for _, raw := range ids {
		row, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range row {
			s, ok := v.(string)
			if !ok || k != "name" && k != "id" || k == "name" && len(s) > modIDNameMaxLen {
				return false
			}
		}
		id, ok := row["id"].(string)
		if !ok || !modIDPattern.MatchString(id) {
			return false
		}
	}
	return true
}
