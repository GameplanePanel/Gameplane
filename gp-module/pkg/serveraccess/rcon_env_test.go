package serveraccess

import "testing"

func TestRCONAliasesUseExactEffectiveNames(t *testing.T) {
	spec := map[string]any{"rcon": map[string]any{"passwordEnv": "admin_key"}, "configSchema": []any{
		map[string]any{"name": "admin_key"},
		map[string]any{"name": "other", "type": "string", "target": "env", "envName": "admin_key"},
		map[string]any{"name": "fileOnly", "target": "file", "envName": "admin_key"},
		map[string]any{"name": "ADMIN_KEY"},
	}}
	env, keys, ok := RCONAliases(spec)
	if !ok || env != "admin_key" || len(keys) != 2 || !keys["admin_key"] || !keys["other"] {
		t.Fatalf("unprotected aliases %q %v %v", env, keys, ok)
	}
	for _, bad := range []map[string]any{
		{"rcon": "broken"},
		{"rcon": map[string]any{"passwordEnv": true}},
		{"rcon": spec["rcon"], "configSchema": []any{map[string]any{"name": "wrong", "envName": true}}},
		{"rcon": spec["rcon"], "configSchema": []any{map[string]any{"name": "key"}, map[string]any{"name": "key"}}},
	} {
		if _, _, ok := RCONAliases(bad); ok {
			t.Fatalf("accepted malformed schema %v", bad)
		}
	}
	if env, keys, ok := RCONAliases(nil); !ok || env != "" || len(keys) != 0 {
		t.Fatal("absent RCON should be inert")
	}
}
