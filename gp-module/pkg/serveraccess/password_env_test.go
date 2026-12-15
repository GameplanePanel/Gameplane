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
