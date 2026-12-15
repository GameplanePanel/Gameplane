package validator

import "testing"

func TestBrokenDeclarationIsolatedDuringRollout(t *testing.T) {
	perms := []any{
		map[string]any{"id": "pause", "action": "actions.run", "selector": map[string]any{"actionId": "pause"}},
		map[string]any{"id": "see", "action": "server.view"},
	}
	spec := map[string]any{"serverAccess": map[string]any{"permissions": perms,
		"roles": []any{map[string]any{"id": "referee", "displayName": "Referee", "permissions": []any{"pause", "see"}}}},
		"capabilities": map[string]any{"actions": []any{map[string]any{"id": "pause", "command": "pause"}}}}
	before, reviewable := EffectiveAccess("verified", spec, "image", "/data")
	if !reviewable || len(before.Permissions) != 2 {
		t.Fatalf("valid declaration %+v", before)
	}
	delete(spec, "capabilities")
	after, reviewable := EffectiveAccess("verified", spec, "image", "/data")
	if reviewable || len(after.Permissions) != 1 || after.Permissions[0].ID != "see" ||
		after.Permissions[0].Definition != before.Permissions[1].Definition ||
		len(after.Roles) != 1 || len(after.Roles[0].Permissions) != 1 || after.Roles[0].Permissions[0] != "see" {
		t.Fatalf("partial definition %v, reviewable %v", after, reviewable)
	}
}
