package access

import (
	"slices"
	"testing"
)

func TestSettingsFieldsOmitsAmbiguousNamesAcrossTargets(t *testing.T) {
	s := Server{Target: Target{Template: "game"}, templateSpec: map[string]any{
		"configSchema": []any{
			map[string]any{"name": "zulu", "target": "env"},
			map[string]any{"name": "file-first", "target": "file"},
			map[string]any{"name": "file-first", "target": "env"},
			map[string]any{"name": "env-first", "target": "env"},
			map[string]any{"name": "env-first", "target": "file"},
			map[string]any{"name": "repeated"},
			map[string]any{"name": "repeated"},
			map[string]any{"name": "repeated"},
			map[string]any{"name": "file", "target": "file"},
			map[string]any{"name": "beta", "target": ""},
			map[string]any{"name": "alpha"},
			map[string]any{"name": ""},
			map[string]any{"name": int64(42)},
			map[string]any{"type": "string"},
			nil,
		},
	}}
	for section, want := range map[string][]string{
		"game":        {"alpha", "beta", "file", "zulu"},
		"environment": {"alpha", "beta", "zulu"},
	} {
		for _, verb := range []string{"view", "edit"} {
			action := "settings." + section + "." + verb
			if got := s.SettingsFields(action); !slices.Equal(got, want) {
				t.Errorf("%s returned %v, want %v", action, got, want)
			}
		}
		for _, id := range []string{"alpha", "beta", "file", "zulu", "file-first", "env-first", "repeated", "", "missing"} {
			if got := s.configField(section, id) != nil; got != slices.Contains(want, id) {
				t.Errorf("%s lookup disagrees with enumeration for %q", section, id)
			}
		}
	}
	s.Target.Template = ""
	if s.SettingsFields("settings.game.view") != nil || s.SettingsFields("settings.environment.edit") != nil {
		t.Fatal("unverified template exposed dynamic settings")
	}
	if got := s.SettingsFields("settings.general.view"); !slices.Equal(got, []string{"description"}) {
		t.Fatalf("static settings changed: %v", got)
	}
}

func TestSettingsFieldsFailClosedOnMissingOrMalformedSchema(t *testing.T) {
	for _, spec := range []map[string]any{
		nil, {}, {"configSchema": nil}, {"configSchema": "broken"},
		{"configSchema": map[string]any{"name": "choice"}}, {"configSchema": []any{nil, "broken"}},
	} {
		s := Server{Target: Target{Template: "game"}, templateSpec: spec}
		kind, label, choices := s.ConfigInput("game", "choice")
		if s.SettingsFields("settings.game.view") != nil || !s.SecretSetting("choice") ||
			kind != "" || label != "" || choices != nil || s.ValidSettingValue("game", "choice", "new") {
			t.Fatalf("invalid schema %T exposed a field", spec["configSchema"])
		}
	}
	const private = "private-value"
	for _, malformed := range []any{
		nil, map[string]any{},
		map[string]any{"name": "other", "type": true},
		map[string]any{"name": "other", "target": "unknown"},
		map[string]any{"name": "other", "envName": int64(1)},
	} {
		s := Server{Target: Target{Template: "game"}, templateSpec: map[string]any{"configSchema": []any{
			map[string]any{"name": "choice", "type": "enum", "displayName": "Choice", "enum": []any{private}, "default": private},
			malformed,
		}}}
		for _, section := range []string{"game", "environment"} {
			kind, label, choices := s.ConfigInput(section, "choice")
			if kind != "password" || label != "Choice" || choices != nil || !s.SecretSetting("choice") {
				t.Fatalf("malformed sibling exposed %s input metadata", section)
			}
		}
	}
}

func TestSettingsFieldsAndConfigInputIsolateReturnedSlices(t *testing.T) {
	options := []any{"first", "second"}
	s := Server{Target: Target{Template: "game"}, templateSpec: map[string]any{"configSchema": []any{
		map[string]any{"name": "mode", "displayName": "Mode", "type": "enum", "enum": options},
		map[string]any{"name": "auth", "envName": "PASSWORD", "type": "password"},
		map[string]any{"name": "alias", "envName": "PASSWORD", "type": "enum", "enum": []any{"private"}},
	}}}
	for _, section := range []string{"game", "environment"} {
		action := "settings." + section + ".view"
		names := s.SettingsFields(action)
		kind, label, choices := s.ConfigInput(section, "mode")
		if !slices.Equal(names, []string{"alias", "auth", "mode"}) || kind != "enum" || label != "Mode" ||
			!slices.Equal(choices, []string{"first", "second"}) || s.SecretSetting("mode") {
			t.Fatalf("unexpected %s controls: %v %q %q %v", section, names, kind, label, choices)
		}
		names[0], choices[0] = "edited", "edited"
		_, _, next := s.ConfigInput(section, "mode")
		if options[0] != "first" || !slices.Equal(next, []string{"first", "second"}) ||
			!slices.Equal(s.SettingsFields(action), []string{"alias", "auth", "mode"}) ||
			!s.ValidSettingValue(section, "mode", "first") || s.ValidSettingValue(section, "mode", "edited") {
			t.Fatal("editing returned slices changed the template snapshot")
		}
		for _, id := range []string{"auth", "alias"} {
			kind, _, choices := s.ConfigInput(section, id)
			if kind != "password" || choices != nil || !s.SecretSetting(id) {
				t.Fatalf("password metadata exposed for %s.%s", section, id)
			}
		}
	}
}
