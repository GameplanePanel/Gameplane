package access

import (
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

func TestSharedTemplateAccessorsReturnIndependentValues(t *testing.T) {
	ctx := t.Context()
	id := scope.WorkloadIdentity{
		Cluster: scope.DefaultCluster, RegistrationUID: "registration",
		Namespace: scope.DefaultNamespace, NamespaceUID: "namespace",
	}
	tmpl := runtimeObject("GameTemplate", "game", "template-uid")
	tmpl.SetNamespace("")
	tmpl.Object["spec"] = map[string]any{
		"versions": []any{map[string]any{
			"id": "stable", "displayName": "Stable",
			"env": []any{map[string]any{"name": "MODE", "value": "easy"}},
		}},
		"configSchema": []any{map[string]any{"name": "mode", "type": "enum", "enum": []any{"easy", "hard"}}},
		"serverAccess": map[string]any{"permissions": []any{map[string]any{"id": "see", "action": "events.view"}}},
	}
	server := func(name string) *unstructured.Unstructured {
		obj := runtimeObject("GameServer", name, name+"-uid")
		obj.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "game"}, "image": "game:" + name}
		return obj
	}
	a, b := server("a"), server("b")
	client := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), tmpl, a, b)
	k := &kube.Client{Dynamic: client}
	rt := Runtime{Registry: kube.NewRegistry(id.Cluster)}
	rt.Registry.Set(id.Cluster, k)
	refs := []InventoryRef{ListedServer(a), ListedServer(b)}
	rows, err := rt.refreshPage(ctx, rt.Registry.PinWorkloadClient(id.Cluster), id, refs, inventoryScan{})
	if err != nil || len(rows) != 2 {
		t.Fatalf("inventory returned %d servers, %v", len(rows), err)
	}
	reads := 0
	for _, action := range client.Actions() {
		if action.Matches("get", kube.GVRs["templates"].Resource) {
			reads++
		}
	}
	if reads != 1 || rows[0].Target.Definitions["see"] == rows[1].Target.Definitions["see"] {
		t.Fatalf("expected one catalog read and independent runtime definitions, got %d reads", reads)
	}
	for i, row := range rows {
		if row.Target.UID != string(refs[i].uid) || row.templateUID != "template-uid" ||
			row.Target.Template != "installation:registration/template-uid" || row.Target.Definitions["see"] == "" {
			t.Fatalf("row %d lost the verified identity or definition", i)
		}
	}

	// Edit nested values in the public views, including a catalog response
	// from the single-server path that retains the full template object.
	view := rows[0].ContentTemplate()
	if err := unstructured.SetNestedField(view.Object, "changed", "spec", "serverAccess", "permissions"); err != nil {
		t.Fatal(err)
	}
	version, ok := rows[0].VersionSelection("stable")
	if !ok {
		t.Fatal("missing version")
	}
	version["env"].([]any)[0].(map[string]any)["value"] = "changed"
	choices := rows[0].VersionChoices()
	choices["versions"].([]any)[0].(map[string]any)["displayName"] = "changed"
	_, _, modes := rows[0].ConfigInput("game", "mode")
	if len(modes) != 2 {
		t.Fatal("missing enum choices")
	}
	modes[0] = "changed"
	detail := rt.resolveObject(ctx, k, id, a)
	full, err := detail.ResolvedTemplate()
	if err != nil {
		t.Fatal(err)
	}
	full.SetUID("changed")
	unstructured.RemoveNestedField(full.Object, "spec", "versions")
	again, err := detail.ResolvedTemplate()
	if err != nil || again.GetUID() != tmpl.GetUID() || !reflect.DeepEqual(again.Object["spec"], tmpl.Object["spec"]) {
		t.Fatalf("catalog response mutated its source: %v", err)
	}
	for _, row := range []Server{rows[0], rows[1], detail} {
		if !reflect.DeepEqual(row.ContentTemplate().Object["spec"], tmpl.Object["spec"]) {
			t.Errorf("public accessor mutated the effective spec of %s", row.Target.Name)
		}
	}
}
