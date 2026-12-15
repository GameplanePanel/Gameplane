package serveraccess

import (
	"reflect"
	"testing"
)

func TestModEnvironmentAliasesAndCopy(t *testing.T) {
	aliases, ok := ModEnvironmentAliases(map[string]any{
		"capabilities": map[string]any{"mods": map[string]any{
			"idList": map[string]any{"env": "IDS"},
			"registry": map[string]any{"providers": []any{
				map[string]any{"provider": "plain"},
				map[string]any{"provider": "a", "modpacks": map[string]any{
					"refEnv": "PACK", "versionEnv": "VER", "apiKeyEnv": "KEY",
					"env": []any{map[string]any{"name": "MODE"}, map[string]any{"name": "SHARED"}},
				}},
				map[string]any{"provider": "b", "modpacks": map[string]any{
					"refEnv": "PACK_B", "env": []any{map[string]any{"name": "SHARED"}},
				}},
			}},
		}},
	})
	want := map[string]ContentAlias{"IDS": IDAlias, "PACK": PackAlias, "VER": PackAlias, "KEY": PackAlias | credentialAlias,
		"MODE": PackAlias, "SHARED": PackAlias, "PACK_B": PackAlias}
	if !ok || !reflect.DeepEqual(aliases, want) {
		t.Fatalf("aliases %v valid %v", aliases, ok)
	}
	ordinary := map[string]any{"name": "MODE_CONFIG", "value": "keep"}
	for name, effect := range aliases {
		env := []any{map[string]any{"name": name, "value": "legacy"}, ordinary, map[string]any{"name": name, "valueFrom": map[string]any{}}}
		for _, choices := range []struct{ pack, ids bool }{{}, {true, false}, {false, true}, {true, true}} {
			got, ok := FilterCopiedContentEnv(env, aliases, choices.pack, choices.ids)
			want := effect&^credentialAlias == PackAlias && choices.pack || effect == IDAlias && choices.ids
			if ok != want || ok && !reflect.DeepEqual(got, []any{ordinary}) || !ok && got != nil {
				t.Fatalf("%q %+v got %v, %v", name, choices, got, ok)
			}
			if env[0].(map[string]any)["name"] != name {
				t.Fatal("filtered the source in place")
			}
			if effect.Credential() != (name == "KEY") {
				t.Fatalf("incorrect credential classification for %q", name)
			}
		}
	}
}

func TestCopiedContentEnvironmentRejectsAppendOverride(t *testing.T) {
	spec := map[string]any{"capabilities": map[string]any{"mods": map[string]any{
		"idList": map[string]any{"env": "START_PARAMS", "mode": "append"},
	}}}
	aliases, ok := ModEnvironmentAliases(spec)
	if !ok || aliases["START_PARAMS"]&IDAlias == 0 {
		t.Fatal("missing ID alias")
	}
	override := []any{map[string]any{"name": "START_PARAMS", "value": "--other-flag"}}
	if _, ok := FilterCopiedContentEnv(override, aliases, true, true); ok {
		t.Fatal("explicit launch parameters can replace the full list")
	}
}

func TestModEnvironmentAliasesRefuseIncompleteRules(t *testing.T) {
	if aliases, ok := ModEnvironmentAliases(map[string]any{}); !ok || len(aliases) != 0 {
		t.Fatal("template without mods")
	}
	for _, mods := range []any{
		"bad",
		map[string]any{"idList": map[string]any{}},
		map[string]any{"registry": map[string]any{"providers": map[string]any{}}},
		map[string]any{"registry": map[string]any{"providers": []any{
			map[string]any{"modpacks": map[string]any{"apiKeyEnv": 1}},
		}}},
		map[string]any{"registry": map[string]any{"providers": []any{
			map[string]any{"modpacks": map[string]any{"env": []any{map[string]any{}}}},
		}}},
	} {
		if _, ok := ModEnvironmentAliases(map[string]any{"capabilities": map[string]any{"mods": mods}}); ok {
			t.Fatalf("ignored malformed alias declaration %v", mods)
		}
	}
	aliases := map[string]ContentAlias{"BOTH": PackAlias | IDAlias}
	for _, env := range [][]any{{map[string]any{}}, {"bad"}, {map[string]any{"name": "BOTH"}}} {
		if _, ok := FilterCopiedContentEnv(env, aliases, true, false); ok {
			t.Fatal("partially authorized or malformed source")
		}
	}
}
