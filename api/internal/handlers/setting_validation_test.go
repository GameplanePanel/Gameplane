package handlers

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestResourceSettingsValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
		want  bool
	}{
		{"requests.cpu", "250m", true}, {"requests.cpu", "0.1m", false},
		{"limits.cpu", float64(1), true}, {"limits.cpu", "1e21", false},
		{"limits.memory", "2Gi", true}, {"limits.memory", "twenty", false},
		{"requests.memory", "-1", false}, {"requests.memory", "500m", false},
		{"storage.size", "5Gi", true}, {"storage.size", "0", false},
		{"storage.storageClassName", "fast.ssd", true}, {"storage.storageClassName", "not valid", false},
		{"storage.storageClassName", false, false}, {"requests.cpu", nil, true},
	} {
		if got := validResourceSetting(tc.field, tc.value); got != tc.want {
			t.Errorf("%s = %v: got %t, want %t", tc.field, tc.value, got, tc.want)
		}
	}
	object := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"resources": map[string]any{
		"requests": map[string]any{"memory": "3Gi"}, "limits": map[string]any{"memory": "2Gi"},
	}}}}
	if withinResourceLimits(object, nil) {
		t.Fatal("memory request above the limit was accepted")
	}
	if err := unstructured.SetNestedField(object.Object, "4Gi", "spec", "resources", "limits", "memory"); err != nil || !withinResourceLimits(object, nil) {
		t.Fatalf("valid combined edit rejected: %v", err)
	}
}

func TestPlacementSettingsValidation(t *testing.T) {
	for _, tc := range []struct {
		field string
		value any
		want  bool
	}{
		{"nodeSelector", map[string]any{"example.org/rack": "north"}, true},
		{"nodeSelector", map[string]any{"invalid label": "north"}, false},
		{"nodeSelector", map[string]any{"rack": false}, false},
		{"nodeSelector", map[string]any{"rack": nil}, false},
		{"tolerations", []any{map[string]any{"operator": "Exists", "effect": "NoSchedule"}}, true},
		{"tolerations", []any{map[string]any{"operator": "Exists", "value": "gpu"}}, false},
		{"tolerations", []any{map[string]any{"operator": "Unrecognized"}}, false},
		{"tolerations", []any{map[string]any{"Operator": "Exists"}}, false},
		{"tolerations", true, false},
		{"affinity", map[string]any{"nodeAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{"nodeSelectorTerms": []any{map[string]any{
			"matchExpressions": []any{map[string]any{"key": "example.org/rack", "operator": "In", "values": []string{"north"}}},
		}}}}}, true},
		{"affinity", map[string]any{"podAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": []any{map[string]any{"topologyKey": "invalid topology"}}}}, false},
		{"affinity", map[string]any{"nodeAffinity": map[string]any{"preferredDuringSchedulingIgnoredDuringExecution": []any{map[string]any{"weight": 101}}}}, false},
		{"affinity", map[string]any{"bogus": 1}, false},
		{"affinity", map[string]any{"NodeAffinity": map[string]any{}}, false},
		{"affinity", map[string]any{"nodeAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": map[string]any{"nodeSelectorTerms": []any{nil}}}}, false},
		{"affinity", map[string]any{"podAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": []any{map[string]any{"topologyKey": "valid", "matchLabelKeys": []any{"bad key"}}}}}, false},
		{"affinity", map[string]any{"podAffinity": map[string]any{"requiredDuringSchedulingIgnoredDuringExecution": []any{map[string]any{"topologyKey": "valid", "labelSelector": map[string]any{}, "matchLabelKeys": []any{"shared"}, "mismatchLabelKeys": []any{"shared"}}}}}, false},
		{"affinity", nil, true},
	} {
		if got := validPlacementSetting(tc.field, tc.value); got != tc.want {
			t.Errorf("%s = %v: got %t, want %t", tc.field, tc.value, got, tc.want)
		}
	}
}
