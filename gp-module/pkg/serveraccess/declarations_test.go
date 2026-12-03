package serveraccess

import (
	"encoding/json"
	"strings"
	"testing"
)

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
