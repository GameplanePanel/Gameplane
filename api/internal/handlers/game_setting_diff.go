package handlers

import (
	"net/http"
	"reflect"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func gameFieldDiff(r *http.Request, b access.Binding, before, after, desired *unstructured.Unstructured) bool {
	b.Server = b.Server.WithSettingResources(desired)
	old, _, err := unstructured.NestedMap(before.Object, "spec", "config")
	if err != nil {
		return false
	}
	next, _, err := unstructured.NestedMap(after.Object, "spec", "config")
	if err != nil {
		return false
	}
	fields := map[string]bool{}
	for id := range old {
		fields[id] = true
	}
	for id := range next {
		fields[id] = true
	}
	for field := range fields {
		a, was := old[field]
		v, now := next[field]
		if was == now && reflect.DeepEqual(a, v) {
			continue
		}
		visible, allowed := false, false
		for _, section := range []string{"game", "environment"} {
			if !b.Server.ValidSettingValue(section, field, v) && (v != nil || now) {
				continue
			}
			view := "settings." + section + ".view"
			see := b.Server.Request(view, sa.Selector{Field: field}, access.Projection(view))
			if b.Snapshot.Decide(see, b.Server.Gates(r.Context())).Status == access.Permitted && !b.Snapshot.SettingBlocked(b.Server, field, false) {
				visible = true
			}
			id := "settings." + section + ".edit"
			op := b.Server.Request(id, sa.Selector{Field: field}, sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}"})
			if settingDecision(r, b, op, v).Status == access.Permitted {
				allowed = true
			}
		}
		if was && !now && !visible {
			if err := unstructured.SetNestedField(desired.Object, a, "spec", "config", field); err != nil {
				return false
			}
		} else if !allowed {
			return false
		}
	}
	unstructured.RemoveNestedField(before.Object, "spec", "config")
	unstructured.RemoveNestedField(after.Object, "spec", "config")
	// An arbitrary env list is not a reviewed named config field; allow an
	// unchanged list to round-trip. Raw environment writes must preserve Blocks.
	prior, _, _ := unstructured.NestedSlice(before.Object, "spec", "env")
	changed, _, _ := unstructured.NestedSlice(after.Object, "spec", "env")
	if !reflect.DeepEqual(prior, changed) {
		for _, field := range b.Server.SettingsFields("settings.environment.view") {
			if b.Snapshot.SettingBlocked(b.Server, field, true) {
				return false
			}
		}
	}
	return true
}
