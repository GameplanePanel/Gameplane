package handlers

import (
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestServerProjectionOwnsRedactedFields(t *testing.T) {
	rt, user, gs, client := countedServer(t)
	ctx := auth.WithUser(t.Context(), user)
	gs.SetAnnotations(map[string]string{
		collaboratorsAnnotation:                            "former-member",
		transferReceiptAnnotation:                          "previous-transfer",
		"kubectl.kubernetes.io/last-applied-configuration": "previous-secret",
		kube.ProtectedConfigKeysAnnotation:                 `["inherited"]`,
	})
	spec := gs.Object["spec"].(map[string]any)
	spec["config"] = map[string]any{"inherited": "private", "ordinary": "public"}
	spec["tolerations"] = []any{map[string]any{"key": "tier", "operator": "Exists"}}
	spec["networking"] = map[string]any{"tunnel": map[string]any{"frp": map[string]any{"caCertificate": "invalid"}}}
	status := gs.Object["status"].(map[string]any)
	status["conditions"] = []any{map[string]any{"type": addressAssignment, "reason": "AddressInUse", "message": "other server"}}
	status["conditionArgs"] = map[string]any{addressAssignment: map[string]any{"server": "other server"}}
	if _, err := client.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}

	for _, mode := range []string{"baseline", "restricted"} {
		t.Run(mode, func(t *testing.T) {
			baseline := mode == "baseline"
			if !baseline {
				if err := blockContentAction(ctx, rt, user.ID, "players.count"); err != nil {
					t.Fatal(err)
				}
			}
			b, ok := evaluateServer(ctx, rt, user.ID, "local", gs.GetNamespace(), gs)
			if !ok || b.Snapshot.FullBaselineRead() != baseline {
				t.Fatal("unexpected server visibility")
			}
			before := b.Server.Object.DeepCopy()
			got := projectCurrentServer(ctx, b)
			for _, key := range []string{collaboratorsAnnotation, transferReceiptAnnotation, "kubectl.kubernetes.io/last-applied-configuration"} {
				if _, present := got.GetAnnotations()[key]; present {
					t.Errorf("exposed annotation %s", key)
				}
			}
			for _, path := range [][]string{
				{"status", "conditionArgs", addressAssignment},
				{"spec", "networking", "tunnel", "frp", "caCertificate"},
			} {
				if _, found, _ := unstructured.NestedFieldNoCopy(got.Object, path...); found {
					t.Errorf("exposed %v", path)
				}
			}
			for key, want := range map[string]int64{"playersOnline": 7, "playersMax": 41} {
				if v, found, _ := unstructured.NestedFieldNoCopy(got.Object, "status", "agent", key); found != baseline || (baseline && v != want) {
					t.Errorf("%s visible=%v value=%v", key, found, v)
				}
			}
			cfg, present, err := unstructured.NestedStringMap(got.Object, "spec", "config")
			if err != nil || present != baseline {
				t.Fatalf("undeclared config visible=%v, baseline=%v, err=%v", present, baseline, err)
			}
			if baseline && cfg["inherited"] != configRedactedMarker {
				t.Error("missing redaction of inherited password")
			}
			conditions, _, _ := unstructured.NestedSlice(got.Object, "status", "conditions")
			if baseline {
				if cfg["ordinary"] != "public" || len(conditions) != 1 || conditions[0].(map[string]any)["message"] != "The requested address is already in use." {
					t.Fatal("expected ordinary config and a sanitized address condition")
				}
			} else if len(conditions) != 0 {
				t.Fatal("restricted projection exposed status conditions")
			}

			// Mutate both a map and its containing slice in the actual response.
			raw, _, _ := unstructured.NestedFieldNoCopy(got.Object, "spec", "tolerations")
			rows, _ := raw.([]any)
			if len(rows) != 1 || rows[0].(map[string]any)["key"] != "tier" {
				t.Fatal("allowed placement field missing")
			}
			rows[0].(map[string]any)["key"] = "changed"
			rows[0] = nil
			if !reflect.DeepEqual(before, b.Server.Object) {
				t.Fatal("projection changed the verified server")
			}
		})
	}
}

func TestConfigRulesReadTemplateWithoutMutation(t *testing.T) {
	template := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{
		"rcon": map[string]any{"passwordEnv": "CONSOLE"},
		"configSchema": []any{
			map[string]any{"name": "password", "type": "password", "envName": "TOKEN", "required": true},
			map[string]any{"name": "alias", "type": "string", "envName": "TOKEN"},
			map[string]any{"name": "console", "type": "string", "envName": "CONSOLE"},
			map[string]any{"name": "ordinary", "type": "string"},
		},
	}}}
	before := template.DeepCopy()
	rules := rulesFromTemplate(template)
	if rules.failClosed || !rules.required["password"] || !rules.redacts("alias") || !rules.redacts("console") ||
		!rules.secretEnv["TOKEN"] || !rules.secretEnv["CONSOLE"] || rules.redacts("ordinary") {
		t.Fatal("lost password or environment alias classification")
	}
	rules.password["ordinary"] = true
	delete(rules.secretEnv, "TOKEN")
	next := rulesFromTemplate(template)
	if next.redacts("ordinary") || !next.secretEnv["TOKEN"] || !reflect.DeepEqual(before, template) {
		t.Fatal("derived rules shared mutable state with another projection or its input")
	}
}

func TestConfigRulesDistinguishAbsentAndMalformedSchema(t *testing.T) {
	for _, tc := range []struct {
		name       string
		object     map[string]any
		failClosed bool
	}{
		{"absent spec", map[string]any{}, false},
		{"absent schema", map[string]any{"spec": map[string]any{}}, false},
		{"null spec", map[string]any{"spec": nil}, true},
		{"typed null spec", map[string]any{"spec": map[string]any(nil)}, true},
		{"invalid spec", map[string]any{"spec": "wrong"}, true},
		{"null schema", map[string]any{"spec": map[string]any{"configSchema": nil}}, true},
		{"typed null schema", map[string]any{"spec": map[string]any{"configSchema": []any(nil)}}, true},
		{"empty schema", map[string]any{"spec": map[string]any{"configSchema": []any{}}}, false},
		{"invalid schema", map[string]any{"spec": map[string]any{"configSchema": map[string]any{}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rules := rulesFromTemplate(&unstructured.Unstructured{Object: tc.object})
			if rules.failClosed != tc.failClosed || rules.redacts("unclassified") != tc.failClosed {
				t.Errorf("unexpected fallback for unclassified fields, failClosed=%v", rules.failClosed)
			}
		})
	}
}
