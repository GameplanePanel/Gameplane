package serveraccess

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestQuickActionBindsOnlyItsOwnImplementation(t *testing.T) {
	spec := moduleTestSpec("arena")
	spec["env"] = map[string]any{"SECRET": "never-disclose"}
	action := moduleTestAction("set-weather {{.Params.weather}}", "weather")
	action["danger"] = true
	other := map[string]any{"id": "other", "command": "SaveWorld"}
	spec["capabilities"] = map[string]any{"actions": []any{action, other}}
	declared := PermissionDefinition{ID: "save", Action: "actions.run", Selector: Selector{ActionID: "other"}}
	c := Candidate{Identity: "installation:local/t", Permissions: []PermissionDefinition{declared}}
	offer := func(image, root string) PermissionDefinition {
		t.Helper()
		got := c.WithInstalledQuickActions(spec, image, root)
		if len(got.QuickActions) != 1 || len(got.AllPermissions()) != 2 || got.AllPermissions()[0].ID != declared.ID {
			t.Fatalf("expected only the undeclared button as a separate choice: %+v", got)
		}
		return got.QuickActions[0]
	}
	first := offer("image", "/data")
	if first.ID != "quick:control" || first.Action != "actions.run" || first.Selector != (Selector{ActionID: "control"}) ||
		first.Definition == "" || first.Meaning["classified"] != true || first.Meaning["danger"] != true ||
		first.Meaning["transport"] != "rcon" || first.Meaning["commandId"] != "control" {
		t.Fatalf("incomplete permission: %+v", first)
	}
	raw, err := json.Marshal(first)
	if err != nil || strings.Contains(string(raw), "never-disclose") || strings.Contains(string(raw), "weather") {
		t.Fatalf("review exposed command, parameters or environment: %s (%v)", raw, err)
	}
	action["displayName"] = "New title"
	other["command"] = "save-game"
	if first.Definition != offer("image", "/data").Definition {
		t.Fatal("a label or unrelated command changed the approval")
	}
	if first.Definition == offer("another", "/data").Definition || first.Definition == offer("image", "/other").Definition {
		t.Fatal("runtime change retained the approval")
	}
	p := action["params"].([]any)[0].(map[string]any)
	p["required"] = true
	if first.Definition == offer("image", "/data").Definition {
		t.Fatal("changed parameters retained the approval")
	}
	delete(p, "required")
	action["command"] = "choose-weather {{.Params.weather}}"
	if first.Definition == offer("image", "/data").Definition {
		t.Fatal("changed command retained the approval")
	}
}

func TestQuickActionEligibility(t *testing.T) {
	c := Candidate{Identity: "installation:local/t"}
	for _, tc := range []struct {
		line, names string
		want        bool
	}{
		{"SaveWorld", "", true},
		{"mp_restartgame {{.Params.seconds}}", "seconds", true},
		{"say {{.Params.message}}", "message", true},
		{"say {{.Params.message}}", "unrelated", false},
		{"say {{.Params.message}}", "message message", false},
		{"exec {{.Params.cfg}}", "cfg", false},
		{"op {{.Params.player}}", "player", false},
		{"list-players", "", false},
		{"listbans", "", false},
		{"KickPlayer {{.Params.eosid}}", "eosid", false},
		{"/ban {{.Params.player}} {{.Params.reason}}", "player reason", false},
		{"{{.Params.raw}}", "raw", false},
		{"", "", false},
	} {
		spec := moduleTestSpec("arena")
		spec["capabilities"] = map[string]any{"actions": []any{moduleTestAction(tc.line, tc.names)}}
		got := c.WithInstalledQuickActions(spec, "image", "/data").QuickActions
		if (len(got) == 1) != tc.want {
			t.Errorf("command %q (%q), want offered=%v, got %+v", tc.line, tc.names, tc.want, got)
		}
	}
}

func TestQuickActionRejectsAmbiguousCatalog(t *testing.T) {
	c := Candidate{Identity: "installation:local/t"}
	spec := moduleTestSpec("arena")
	action := moduleTestAction("SaveWorld", "")
	for _, actions := range [][]any{
		{action, action}, append(make([]any, 32), action),
		{map[string]any{"id": "bogus", "command": "SaveWorld", "commands": []any{"save"}}},
		{map[string]any{"id": "bogus", "command": "SaveWorld", "danger": "yes"}},
		{map[string]any{"id": "bogus", "commands": []any{"SaveWorld", "list"}}},
	} {
		spec["capabilities"] = map[string]any{"actions": actions}
		if got := c.WithInstalledQuickActions(spec, "image", "/data").QuickActions; len(got) != 0 {
			t.Errorf("offered an ambiguous command: %+v", got)
		}
	}
}

func TestQuickActionReferenceIsExact(t *testing.T) {
	id := strings.Repeat("a", 63)
	ref := PermissionReference{ID: QuickActionID(id), Template: "installation:local/t", Definition: "digest"}
	sel := Selector{Template: ref.Template, Definition: ref.Definition, ActionID: id}
	g := Grant{Action: "actions.run", TemplatePermission: &ref}
	if err := ValidateGrant(g); err != nil {
		t.Fatalf("unresolved reference: %v", err)
	}
	g.Selectors = []Selector{sel}
	if !g.Covers(sel) {
		t.Fatal("qualified reference lost its selector")
	}
	for _, change := range []func(*Grant){
		func(g *Grant) { g.Action = "server.view"; g.Selectors = nil },
		func(g *Grant) { g.Selectors[0].Template = "other" },
		func(g *Grant) { g.Selectors[0].Definition = "other" },
		func(g *Grant) { g.Selectors[0].ActionID = "other" },
		func(g *Grant) { g.Selectors = append(g.Selectors, sel) },
		func(g *Grant) { g.TemplatePermission.ID += "a"; g.Selectors = nil },
		func(g *Grant) { g.TemplatePermission.ID = "quick:"; g.Selectors = nil },
		func(g *Grant) { g.TemplatePermission.ID = "unknown:control"; g.Selectors = nil },
	} {
		copyRef := ref
		invalid := Grant{Action: g.Action, TemplatePermission: &copyRef, Selectors: []Selector{sel}}
		change(&invalid)
		if ValidateGrant(invalid) == nil {
			t.Errorf("accepted mismatched reference: %+v %+v", copyRef, invalid)
		}
	}
}
