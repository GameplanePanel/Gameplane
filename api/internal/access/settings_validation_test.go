package access

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestSettingValidationMatchesOperator(t *testing.T) {
	s := Server{Target: Target{Template: "game"}, templateSpec: map[string]any{
		"configSchema": []any{
			map[string]any{"name": "title", "type": "string", "minLength": int64(2), "maxLength": int64(4)},
			map[string]any{"name": "password", "type": "password", "required": true, "maxLength": int64(4)},
			map[string]any{"name": "enabled", "type": "bool", "required": true, "default": "T"},
			map[string]any{"name": "choice", "type": "enum", "required": true, "enum": []any{"first", "second"}, "default": "stale"},
			map[string]any{"name": "port", "type": "int", "required": true, "default": "25565", "min": int64(1), "max": int64(65535)},
			map[string]any{"name": "invalid-port", "type": "int", "default": "65536", "max": int64(65535)},
		},
	}}
	for _, section := range []string{"game", "environment"} {
		for _, tc := range []struct {
			key   string
			value any
			want  bool
		}{
			{"title", "a", false}, {"title", "é", true}, {"title", "🙂", true}, {"title", "🙂x", false},
			{"password", "éé", true}, {"password", "ééé", false}, {"password", nil, false}, {"password", "", false},
			{"enabled", nil, true}, {"enabled", "", false}, {"enabled", "yes", false}, {"enabled", true, false},
			{"port", nil, true}, {"port", "", false}, {"invalid-port", nil, false}, {"invalid-port", "", true},
			{"choice", nil, false}, {"choice", "second", true}, {"unknown", nil, false},
		} {
			if got := s.ValidSettingValue(section, tc.key, tc.value); got != tc.want {
				t.Errorf("%s.%s input %v: got %v, want %v", section, tc.key, tc.value, got, tc.want)
			}
		}
		for _, value := range []string{"true", "True", "TRUE", "t", "T", "1", "false", "False", "FALSE", "f", "F", "0"} {
			if !s.ValidSettingValue(section, "enabled", value) {
				t.Errorf("valid %s boolean %q rejected", section, value)
			}
		}
	}
}

func TestRequiredMemorySettingChecksEffectiveLimit(t *testing.T) {
	field := map[string]any{"name": "heap", "type": "string", "required": true, "autoFromMemoryLimit": map[string]any{"percent": int64(75)}, "minLength": int64(5), "maxLength": int64(5)}
	s := Server{Target: Target{Template: "game"}, templateSpec: map[string]any{"configSchema": []any{field}}}
	check := func(server Server, want bool) {
		t.Helper()
		for _, input := range []any{nil, ""} {
			if got := server.ValidSettingValue("game", "heap", input); got != want {
				t.Fatalf("heap fallback on %v: got %v want %v", input, got, want)
			}
		}
	}
	object := func(memory string) *unstructured.Unstructured {
		limits := map[string]any{"cpu": "2"}
		if memory != "" {
			limits["memory"] = memory
		}
		return &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"resources": map[string]any{"limits": limits}}}}
	}
	check(s, false)
	s.templateSpec["resources"] = map[string]any{"limits": map[string]any{"memory": "8Gi"}}
	s.Object = object("")
	check(s, true) // 6144M
	for _, limit := range []string{"0", "1Mi", "1Gi", "bogus"} {
		check(s.WithSettingResources(object(limit)), false)
	}
	check(s, true)
	s.Object = object("1Mi")
	check(s, false)
	check(s.WithSettingResources(object("")), true)
	check(s.WithSettingResources(object("4Gi")), true)
	field["default"] = "1234M"
	if !s.ValidSettingValue("game", "heap", nil) || s.ValidSettingValue("game", "heap", "") {
		t.Fatal("explicit empty must skip the template default")
	}
}

func TestCredentialAliasesAreWriteOnlyInSettingsAndEffectiveTemplate(t *testing.T) {
	const private = "sensitive-provider-value"
	row := map[string]any{"name": "auth", "envName": "API_KEY", "type": "enum", "default": private, "enum": []any{private}, "placeholder": private}
	env := []any{map[string]any{"name": "API_KEY", "value": private}, map[string]any{"name": "SAFE", "value": "preserve"}}
	pack := map[string]any{"apiKeyEnv": "API_KEY", "env": env}
	mods := map[string]any{"registry": map[string]any{"providers": []any{map[string]any{"provider": "ftb", "modpacks": pack}}}}
	spec := map[string]any{"configSchema": []any{row}, "capabilities": map[string]any{"mods": mods},
		"env": env, "versions": []any{map[string]any{"id": "current", "env": env}}}
	spec["customVersion"] = map[string]any{"loaders": []any{map[string]any{"loader": "forge", "env": env}}}
	s := Server{Target: Target{Template: "game"}, templateSpec: spec}
	b := Binding{Server: s}
	tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	tmpl.SetAnnotations(map[string]string{"kubectl.kubernetes.io/last-applied-configuration": private})
	for _, section := range []string{"game", "environment"} {
		kind, _, choices := s.ConfigInput(section, "auth")
		if kind != "password" || len(choices) != 0 || !s.SecretSetting("auth") {
			t.Fatalf("credential exposed as ordinary %s field", section)
		}
	}
	view := b.WithControlHints(t.Context(), tmpl)
	encoded, err := json.Marshal(view.Object)
	if err != nil || strings.Contains(string(encoded), private) || strings.Count(string(encoded), "preserve") != 4 {
		t.Fatalf("incorrect template projection: %s %v", encoded, err)
	}
	if row["type"] != "enum" || row["default"] != private || env[0].(map[string]any)["value"] != private {
		t.Fatal("projection modified the stored template")
	}
}

func TestConsolePasswordAliasesHiddenAcrossEffectiveSettings(t *testing.T) {
	const private = "sensitive-console-data"
	env := []any{
		map[string]any{"name": "AUTH", "value": private},
		map[string]any{"name": "AUTH", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": private}}},
		map[string]any{"name": "ordinary", "value": "unchanged"},
	}
	schema := []any{
		map[string]any{"name": "AUTH", "default": private},
		map[string]any{"name": "alias", "envName": "AUTH", "type": "enum", "enum": []any{private}, "placeholder": private},
		map[string]any{"name": "file", "envName": "AUTH", "target": "file", "type": "string", "default": "unchanged"},
	}
	pack := map[string]any{"provider": "ftb", "modpacks": map[string]any{"env": env}}
	spec := map[string]any{
		"configSchema": schema, "rcon": map[string]any{"passwordEnv": "AUTH"},
		"env": env, "versions": []any{map[string]any{"env": env}},
		"capabilities": map[string]any{"mods": map[string]any{"registry": map[string]any{"providers": []any{pack}}}},
	}
	s := Server{Target: Target{Template: "game"}, templateSpec: spec}
	for _, section := range []string{"game", "environment"} {
		for _, key := range []string{"AUTH", "alias"} {
			kind, _, choices := s.ConfigInput(section, key)
			if kind != "password" || len(choices) != 0 || !s.SecretSetting(key) {
				t.Fatalf("%s.%s exposed a console password", section, key)
			}
		}
	}
	if s.SecretSetting("file") {
		t.Fatal("file-only setting cannot supply the console password")
	}
	tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	view := (Binding{Server: s}).WithControlHints(t.Context(), tmpl)
	encoded, err := json.Marshal(view.Object)
	if err != nil || strings.Contains(string(encoded), private) || strings.Count(string(encoded), "unchanged") != 4 ||
		strings.Count(string(encoded), `"type":"password"`) != 2 {
		t.Fatalf("console password projection failed: %s %v", encoded, err)
	}
	if schema[0].(map[string]any)["default"] != private || env[0].(map[string]any)["value"] != private {
		t.Fatal("projection mutated the source")
	}
	spec["rcon"] = map[string]any{"passwordEnv": true}
	view = (Binding{Server: s}).WithControlHints(t.Context(), tmpl)
	encoded, err = json.Marshal(view.Object)
	if err != nil || strings.Contains(string(encoded), private) || !s.SecretSetting("file") {
		t.Fatal("malformed console credential reference exposed settings")
	}
}

func TestPasswordFieldsProtectSharedVariablesAndRelatedDefaults(t *testing.T) {
	const private = "sensitive-field-value"
	schema := []any{
		map[string]any{"name": "also", "envName": "TOKEN", "default": private, "type": "string"},
		map[string]any{"name": "original", "envName": "TOKEN", "type": "password", "default": private},
		map[string]any{"name": "file", "target": "file", "type": "password", "default": private},
	}
	spec := map[string]any{"configSchema": schema, "env": []any{
		map[string]any{"name": "TOKEN", "value": private},
		map[string]any{"name": "original", "value": "keep"},
		map[string]any{"name": "file", "value": "keep"},
	}}
	s := Server{templateSpec: spec}
	if !s.SecretSetting("also") || !s.SecretSetting("file") {
		t.Fatal("password alias or file password treated as ordinary")
	}
	view := (Binding{Server: s}).WithControlHints(t.Context(), &unstructured.Unstructured{Object: map[string]any{"spec": spec}})
	encoded, err := json.Marshal(view.Object)
	if err != nil || strings.Contains(string(encoded), private) || strings.Count(string(encoded), "keep") != 2 {
		t.Fatalf("credential alias projection: %s %v", encoded, err)
	}
}
