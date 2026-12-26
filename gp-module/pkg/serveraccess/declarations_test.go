package serveraccess

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestVintageStoryPlayerCountReview(t *testing.T) {
	command := map[string]any{"id": "server-stats", "command": "stats"}
	rcon := map[string]any{"protocol": "source"}
	spec := map[string]any{
		"game": "vintage-story", "rcon": rcon,
		"capabilities": map[string]any{"actions": []any{command}},
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "stats", "action": "actions.run", "selector": map[string]any{"actionId": "server-stats"}},
		}},
	}
	review := func(want ...string) string {
		t.Helper()
		c, err := TemplateCandidate("verified", spec, "image", "/data")
		if err != nil || len(c.Permissions) != 1 {
			t.Fatalf("review stats: %v %v", c, err)
		}
		p := c.Permissions[0]
		got, _ := p.Meaning["requires"].([]string)
		if !slices.Equal(got, want) {
			t.Fatalf("reviewed prerequisites %v, want %v", got, want)
		}
		if slices.Contains(want, "players.count") && p.Meaning["transport"] != "rcon" {
			t.Fatal("review omitted the effective RCON transport")
		}
		return p.Definition
	}
	// The pre-classification definition of these same inputs required only
	// server.view. Its approval must not authorize a player count.
	const legacy = "sha256:8dfe382d96658ca6cca993386fa338e9cf78a61acf3334361aaf857a9b84411f"
	base := review("server.view", "players.count")
	if base == "" || base == legacy {
		t.Fatal("new effect retained the old approval")
	}
	command["displayName"] = "Online"
	if review("server.view", "players.count") != base {
		t.Fatal("a cosmetic change invalidated the review")
	}
	command["transport"] = "rcon"
	command["params"] = []any{}
	if review("server.view", "players.count") == base {
		t.Fatal("new implementation retained the old definition")
	}
	for key, value := range map[string]any{
		"command": "stats extra", "commands": []any{"stats", "stop"},
		"transport": "stdin", "params": []any{map[string]any{"name": "player"}},
	} {
		old := command[key]
		command[key] = value
		review("server.view")
		command[key] = old
	}
	rcon["protocol"] = "websocket"
	review("server.view")
	rcon["protocol"] = "source"
	spec["game"] = "another-game"
	review("server.view")
}

func TestEffectiveDeclarationSemantics(t *testing.T) {
	const identity = "oci:catalog/cs2#signer"
	pause := map[string]any{"id": "pause", "displayName": "Pause match", "command": "pause", "transport": "rcon"}
	metrics := []any{map[string]any{"id": "fps", "command": "fps"}}
	permissions := []map[string]any{
		{"id": "see", "action": "server.view"},
		{"id": "pause", "action": "actions.run", "selector": map[string]any{"actionId": "pause"}},
		{"id": "fps", "action": "metrics.view", "selector": map[string]any{"field": "fps"}},
		{"id": "host", "action": "settings.game.edit", "selector": map[string]any{"field": "hostname"}},
		{"id": "motd", "action": "files.read", "selector": map[string]any{"path": "tf/cfg/motd_text.txt", "mode": "exact"}},
		{"id": "players", "action": "players.kick"},
	}
	spec := map[string]any{"serverAccess": map[string]any{"permissions": permissions}, "game": "cs2", "env": map[string]any{"TOKEN": "unprintable-secret"},
		"capabilities": map[string]any{"actions": []any{pause}, "status": map[string]any{"metrics": metrics}, "players": map[string]any{"kick": "kick"}},
		"configSchema": []any{map[string]any{"name": "hostname", "type": "string"}}}
	build := func() Candidate {
		c, err := TemplateCandidate(identity, spec, "approved-image", "/data")
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	base := build()
	if base.Identity != identity || len(base.Permissions) != len(permissions) {
		t.Fatal(base)
	}
	raw, _ := json.Marshal(base)
	if strings.Contains(string(raw), "unprintable-secret") {
		t.Fatal("private backing value leaked into review")
	}
	pause["displayName"] = "Pause"
	if build().Permissions[1].Definition != base.Permissions[1].Definition {
		t.Fatal("display name changed semantics")
	}
	pause["command"] = "quit"
	changed := build()
	if changed.Permissions[1].Definition == base.Permissions[1].Definition || changed.Permissions[2].Definition != base.Permissions[2].Definition {
		t.Fatal("changed command was not independently suspended")
	}
	if TemplateRoleID(identity, "referee") == TemplateRoleID("different-publisher", "referee") {
		t.Fatal("role alias collision")
	}
	for _, bad := range []map[string]any{
		{"permissions": []any{map[string]any{"id": "missing", "action": "actions.run", "selector": map[string]any{"actionId": "unknown"}}}},
		{"permissions": []any{map[string]any{"id": "invalid", "action": "unknown"}}},
		{"permissions": []any{map[string]any{"id": "invalid", "action": "files.read", "selector": map[string]any{"path": "../x", "mode": "exact"}}}},
		{"permissions": 42}, {"permissions": func() {}},
	} {
		spec["serverAccess"] = bad
		if _, err := TemplateCandidate(identity, spec, "img", "/data"); err == nil {
			t.Fatalf("invalid declarations accepted: %v", bad)
		}
	}
	if c, err := TemplateCandidate(identity, nil, "", ""); err != nil || len(c.Permissions) != 0 {
		t.Fatal(c, err)
	}
}

func TestContentPermissionMeaningIncludesTheReviewedProvider(t *testing.T) {
	loader := map[string]any{"path": "plugins", "displayName": "Plugins"}
	provider := map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "PACK"}}
	mods := map[string]any{"registry": map[string]any{"providers": []any{provider}}, "loaders": map[string]any{"paper": loader}}
	spec := map[string]any{
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "pack", "action": "content.packInstall"},
			map[string]any{"id": "motd", "action": "files.read", "selector": map[string]any{"path": "motd", "mode": "exact"}},
			map[string]any{"id": "see", "action": "server.view"},
		}},
		"capabilities": map[string]any{"mods": mods},
	}
	build := func() []PermissionDefinition {
		t.Helper()
		c, err := TemplateCandidate("verified", spec, "image", "/data")
		if err != nil || len(c.Permissions) != 3 {
			t.Fatalf("build content: %v %v", c, err)
		}
		return c.Permissions
	}
	first := build()
	loader["displayName"] = "Extensions"
	renamed := build()
	if first[0].Definition != renamed[0].Definition || first[1].Definition != renamed[1].Definition || loader["displayName"] != "Extensions" {
		t.Fatal("loader presentation changed access or mutated the input")
	}
	provider["modpacksOnly"] = true
	changed := build()
	if changed[0].Definition == first[0].Definition || changed[2].Definition != first[2].Definition {
		t.Fatal("provider policy change must suspend only the affected permissions")
	}
	if raw, _ := json.Marshal(changed); strings.Contains(string(raw), "PACK") {
		t.Fatal("provider details exposed in the preview")
	}
}

func TestEnvironmentPermissionCannotSelectRenderedFile(t *testing.T) {
	spec := map[string]any{
		"serverAccess": map[string]any{"permissions": []any{map[string]any{"id": "setting", "action": "settings.environment.edit", "selector": map[string]any{"field": "setting"}}}},
		"configSchema": []any{map[string]any{"name": "setting", "target": "file"}},
	}
	if _, err := TemplateCandidate("verified", spec, "image", "/data"); err == nil {
		t.Fatal("file-only setting approved as environment")
	}
}

func TestFieldDefinitionDistinguishesCredentialAliases(t *testing.T) {
	pack := map[string]any{"refEnv": "PACK"}
	spec := map[string]any{
		"serverAccess": map[string]any{"permissions": []any{map[string]any{"id": "setting", "action": "settings.game.edit", "selector": map[string]any{"field": "option"}}}},
		"configSchema": []any{map[string]any{"name": "option", "envName": "OPTION"}},
		"capabilities": map[string]any{"mods": map[string]any{"idList": map[string]any{"env": "OPTION", "mode": "append", "format": "({{ids}})"}, "registry": map[string]any{"providers": []any{map[string]any{"provider": "curseforge", "modpacks": pack}}}}},
	}
	build := func() string {
		t.Helper()
		c, err := TemplateCandidate("verified", spec, "image", "/data")
		if err != nil || len(c.Permissions) != 1 {
			t.Fatalf("build field: %v %v", c, err)
		}
		return c.Permissions[0].Definition
	}
	before := build()
	pack["apiKeyEnv"] = "OPTION"
	if build() == before {
		t.Fatal("a protected append field became a credential without invalidating the approval")
	}
}
