package serveraccess

import (
	"reflect"
	"testing"
)

func TestPasswordAliasesRespectEffectiveVariableAndFileTargets(t *testing.T) {
	spec := map[string]any{"configSchema": []any{
		map[string]any{"name": "other", "envName": "hunter", "type": "enum"},
		map[string]any{"name": "hunter", "type": "password"},
		map[string]any{"name": "origin", "envName": "OVERRIDE", "type": "password"},
		map[string]any{"name": "OVERRIDE", "type": "string"},
		map[string]any{"name": "HUNTER"},
		map[string]any{"name": "file", "target": "file", "type": "password"},
		map[string]any{"name": "fileOnly", "envName": "file"},
		map[string]any{"name": "unused", "envName": "origin"},
		map[string]any{"name": "moved", "target": "file", "envName": "hunter"},
	}}
	env, keys, ok := PasswordAliases(spec)
	if !ok || !reflect.DeepEqual(env, map[string]bool{"hunter": true, "OVERRIDE": true}) ||
		!reflect.DeepEqual(keys, map[string]bool{"other": true, "hunter": true, "OVERRIDE": true, "origin": true, "file": true}) {
		t.Fatalf("unexpected password aliases %#v %#v valid=%v", env, keys, ok)
	}
	if names, fields, valid := PasswordAliases(nil); !valid || len(names) != 0 || len(fields) != 0 {
		t.Fatal("absent schema produced password aliases")
	}
}

func TestPasswordAliasesRejectMalformedOrAmbiguousSchemas(t *testing.T) {
	for _, schema := range []any{
		false,
		[]any{"invalid"},
		[]any{map[string]any{"name": "duplicate", "type": "password"}, map[string]any{"name": "duplicate"}},
		[]any{map[string]any{"name": "typed", "type": false}},
		[]any{map[string]any{"name": "typed", "envName": false}},
		[]any{map[string]any{"name": "typed", "target": "other"}},
	} {
		if _, _, valid := PasswordAliases(map[string]any{"configSchema": schema}); valid {
			t.Fatalf("accepted malformed schema %#v", schema)
		}
	}
}

func TestTemplatePasswordsIncludeConsoleProviderAndTypedCredentials(t *testing.T) {
	pack := map[string]any{"refEnv": "SOURCE", "apiKeyEnv": "PROVIDER"}
	mods := map[string]any{"registry": map[string]any{"providers": []any{map[string]any{"modpacks": pack}}}}
	spec := map[string]any{
		"capabilities": map[string]any{"mods": mods},
		"rcon":         map[string]any{"passwordEnv": "ADMIN"},
		"configSchema": []any{
			map[string]any{"name": "login", "type": "password", "envName": "LOGIN"},
			map[string]any{"name": "extra", "envName": "LOGIN"},
			map[string]any{"name": "ADMIN"},
			map[string]any{"name": "provider", "envName": "PROVIDER"},
			map[string]any{"name": "source", "envName": "SOURCE"},
			map[string]any{"name": "file", "target": "file", "envName": "ADMIN"},
		},
	}
	env, keys, valid := TemplatePasswords(spec)
	if !valid || !reflect.DeepEqual(env, map[string]bool{"ADMIN": true, "PROVIDER": true, "LOGIN": true}) ||
		!reflect.DeepEqual(keys, map[string]bool{"login": true, "extra": true, "ADMIN": true, "provider": true}) {
		t.Fatalf("credential projection: %#v %#v valid=%v", env, keys, valid)
	}
	for _, name := range []string{"capabilities", "rcon", "configSchema"} {
		value := spec[name]
		spec[name] = false
		if variables, fields, ok := TemplatePasswords(spec); ok || variables != nil || fields != nil {
			t.Fatalf("partial credential projection for invalid %s", name)
		}
		spec[name] = value
	}
}
