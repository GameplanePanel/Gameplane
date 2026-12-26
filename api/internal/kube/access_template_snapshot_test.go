package kube

import (
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestAccessTemplatePageRejectsMalformedSpec(t *testing.T) {
	page := NewAccessTemplatePage(nil, "", "registration")
	for _, tc := range []struct {
		name   string
		object map[string]any
	}{
		{"absent", map[string]any{}},
		{"null", map[string]any{"spec": nil}},
		{"nil map", map[string]any{"spec": map[string]any(nil)}},
		{"scalar", map[string]any{"spec": "invalid"}},
		{"list", map[string]any{"spec": []any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpl := &unstructured.Unstructured{Object: tc.object}
			tmpl.SetUID("template-uid")
			got, err := page.Resolve(t.Context(), tmpl, "image", "/data")
			if err == nil || got.Identity != "" || got.Reviewable || len(got.Definitions) != 0 || len(got.TemplateRoles) != 0 {
				t.Fatalf("invalid spec acquired an identity or definitions: %+v, %v", got, err)
			}
		})
	}
}

func TestAccessTemplatePageReturnsIndependentCandidates(t *testing.T) {
	page := NewAccessTemplatePage(nil, "", "registration")
	tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"serverAccess": map[string]any{
			"permissions": []any{map[string]any{"id": "see", "action": "events.view"}},
			"roles":       []any{map[string]any{"id": "observer", "displayName": "Observer", "permissions": []any{"see"}}},
		},
	}}}
	tmpl.SetUID("template-uid")
	before := tmpl.DeepCopy()
	resolve := func() AccessTemplate {
		t.Helper()
		result, err := page.Resolve(t.Context(), tmpl, "image", "/data")
		if err != nil || !result.Reviewable || result.Identity != "installation:registration/template-uid" ||
			len(result.Permissions) != 1 || result.Definitions["see"] == "" ||
			len(result.Roles) != 1 || len(result.Roles[0].Permissions) != 1 {
			t.Fatalf("invalid candidate: %+v, %v", result, err)
		}
		return result
	}
	first, second := resolve(), resolve()
	first.Roles[0].Permissions[0] = "changed"
	first.Permissions[0].Meaning["action"] = "changed"
	delete(first.Definitions, "see")
	if second.Roles[0].Permissions[0] != "see" || second.Permissions[0].Meaning["action"] != "events.view" ||
		second.Definitions["see"] == "" || !reflect.DeepEqual(tmpl, before) {
		t.Fatal("candidate edits changed another result or the admitted template")
	}
}
