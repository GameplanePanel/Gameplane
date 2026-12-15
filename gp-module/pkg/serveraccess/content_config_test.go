package serveraccess

import "testing"

// The fields and launch format mirror ark-survival-ascended, dayz and cs2
// at GameplanePanel/module@d33222bbe3.
func TestContentConfigurationUsesEffectiveEnvironmentNames(t *testing.T) {
	ids := map[string]any{"env": "MOD_LIST", "mode": "replace"}
	packs := map[string]any{"refEnv": "CS2_HOST_WORKSHOP_COLLECTION", "env": []any{map[string]any{"name": "TYPE"}}}
	fields := []any{
		map[string]any{"name": "MOD_LIST", "default": ""},
		map[string]any{"name": "collection", "envName": "CS2_HOST_WORKSHOP_COLLECTION"},
		map[string]any{"name": "TYPE", "target": "file"},
		map[string]any{"name": "ordinary", "contentControl": "mods"},
	}
	spec := map[string]any{"configSchema": fields, "capabilities": map[string]any{"mods": map[string]any{
		"idList":   ids,
		"registry": map[string]any{"providers": []any{map[string]any{"modpacks": packs}}},
	}}}
	rules, ok := ModConfigurationAliases(spec)
	if !ok || len(rules) != 2 || rules["MOD_LIST"].Control() != "mods" || rules["collection"].Control() != "modpack" ||
		rules["ordinary"].Control() != "" || rules["TYPE"].Control() != "" {
		t.Fatalf("rules %#v", rules)
	}
	for _, key := range []string{"MOD_LIST", "collection"} {
		if !rules[key].Allows("") || !rules[key].Allows(nil) || rules[key].Allows("123") || rules[key].Allows(123) {
			t.Fatalf("unverified override %q", key)
		}
	}
	spec["configSchema"] = append(fields, map[string]any{"name": "collection", "target": "file"})
	if _, ok := ModConfigurationAliases(spec); ok {
		t.Fatal("duplicate field hid an alias")
	}
}

func TestContentConfigurationRejectsExplicitProviderCredentials(t *testing.T) {
	spec := map[string]any{
		"configSchema": []any{map[string]any{"name": "input", "envName": "TOKEN", "type": "string", "default": "fallback"}},
		"capabilities": map[string]any{"mods": map[string]any{"registry": map[string]any{
			"providers": []any{map[string]any{"modpacks": map[string]any{"refEnv": "PACK", "apiKeyEnv": "TOKEN"}}},
		}}},
	}
	rules, ok := ModConfigurationAliases(spec)
	rule := rules["input"]
	if !ok || !rule.Credential() || rule.Control() != "protected" || rule.DisplayDefault("fallback") ||
		rule.Allows("fallback") || rule.Allows("other") || !rule.Allows(nil) {
		t.Fatal("provider credential was handled as ordinary configuration")
	}
}

func TestContentConfigurationDoesNotExposePrivateDefaults(t *testing.T) {
	const args = "Map?listen -Limit=80"
	launch := ContentConfigRule{Alias: IDAlias | appendAlias, fallback: args, appendMods: true}
	if !launch.DisplayDefault(args) || launch.DisplayDefault("Map -mOds=1") || launch.DisplayDefault(10) {
		t.Fatal("invalid launch default")
	}
	for _, kind := range []ContentAlias{PackAlias, IDAlias, IDAlias | appendAlias, PackAlias | IDAlias} {
		rule := ContentConfigRule{Alias: kind, fallback: "hidden"}
		if !rule.Allows("hidden") || rule.DisplayDefault("hidden") {
			t.Fatal("using a private default does not permit its display")
		}
	}
	var ordinary ContentConfigRule
	if !ordinary.DisplayDefault("label") {
		t.Fatal("ordinary field unexpectedly hidden")
	}
}

func TestContentAppendLaunchParameters(t *testing.T) {
	const launch = "TheIsland_WP?listen?Port=7777?RCONPort=27020?RCONEnabled=True -WinLiveMaxPlayers=70"
	ids := map[string]any{"env": "ASA_START_PARAMS", "mode": "append", "format": " -mods={{ids}}"}
	spec := map[string]any{
		"configSchema": []any{map[string]any{"name": "ASA_START_PARAMS", "default": launch}},
		"capabilities": map[string]any{"mods": map[string]any{"idList": ids}},
	}
	rules, ok := ModConfigurationAliases(spec)
	rule := rules["ASA_START_PARAMS"]
	if !ok || rule.Control() != "appendMods" {
		t.Fatalf("append rules %#v", rules)
	}
	for _, valid := range []string{launch, "ScorchedEarth_WP?listen?Port=7779 -WinLiveMaxPlayers=21", "TheIsland_WP?SessionName=Friends +MaxPlayers=21", ""} {
		if !rule.Allows(valid) {
			t.Errorf("refused ordinary arguments %q", valid)
		}
	}
	for _, override := range []string{"-mods=1", "-MoDS=2", "--MODS=3", "?mods=4", "-mods 5", "-mo\"\"ds=6", "$(" + "FLAGS)", "-m\\ods=7", "%2Dmods%3D1", "-mo\tds=8", "-mo\nds=9", "-mo ds=10", "-mo-ds=11", "-mo_ds=12", "-mo.ds=13", "-mo\u200Bds=14", "-mOdS=20,21", "-ActiveMods=42", ";echo", "\x00"} {
		if rule.Allows(launch + " " + override) {
			t.Errorf("unverified arguments %q", override)
		}
	}
	ids["format"] = " /workshop={{ids}}"
	rules, ok = ModConfigurationAliases(spec)
	rule = rules["ASA_START_PARAMS"]
	if !ok || rule.Control() != "protected" || rule.Allows("custom") || !rule.Allows(launch) {
		t.Fatal("guessed the semantics of an unfamiliar launch flag")
	}
}
