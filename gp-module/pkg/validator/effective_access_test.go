package validator

import (
	"errors"
	"reflect"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

type unrelatedSchemaDefault struct{ encoded bool }

func (d *unrelatedSchemaDefault) MarshalYAML() (any, error) {
	d.encoded = true
	return nil, errors.New("unexpected YAML encoding of unrelated schema default")
}

func TestEffectiveAccessSkipsEncodingWithoutDeclarations(t *testing.T) {
	for _, identity := range []string{"verified", ""} {
		value := &unrelatedSchemaDefault{}
		spec := map[string]any{
			"configSchema": []any{
				map[string]any{"name": "mode", "type": "enum", "enum": []any{"easy", "hard"}},
				map[string]any{"name": "motd", "type": "string", "default": value},
			},
			"capabilities": map[string]any{"actions": []any{map[string]any{"id": "pause", "command": "pause"}}},
		}
		got, reviewable := EffectiveAccess(identity, spec, "image", "/data")
		if value.encoded || !reviewable || !reflect.DeepEqual(got, sa.Candidate{Identity: identity}) {
			t.Fatalf("identity %q: encoded=%v reviewable=%v candidate=%+v", identity, value.encoded, reviewable, got)
		}
	}
}

func TestEffectiveAccessRejectsMalformedDeclarations(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value any
	}{
		{"null", nil},
		{"wrong shape", []any{}},
		{"unknown field", map[string]any{"unexpected": true}},
		{"unknown action", map[string]any{"permissions": []any{map[string]any{"id": "see", "action": "unknown"}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, identity := range []string{"verified", ""} {
				got, reviewable := EffectiveAccess(identity, map[string]any{"serverAccess": tc.value}, "image", "/data")
				if reviewable || !reflect.DeepEqual(got, sa.Candidate{Identity: identity}) {
					t.Fatalf("identity %q: reviewable=%v candidate=%+v", identity, reviewable, got)
				}
			}
		})
	}
}

func TestEffectiveAccessRechecksChangedDeclarations(t *testing.T) {
	permission := map[string]any{"id": "see", "action": "server.view"}
	spec := map[string]any{"serverAccess": map[string]any{"permissions": []any{permission}}}
	first, ok := EffectiveAccess("verified", spec, "image", "/data")
	if !ok || len(first.Permissions) != 1 || first.Permissions[0].Action != "server.view" {
		t.Fatalf("initial permission: %+v", first)
	}
	permission["action"] = "events.view"
	next, ok := EffectiveAccess("verified", spec, "image", "/data")
	if !ok || len(next.Permissions) != 1 || next.Permissions[0].Action != "events.view" ||
		next.Permissions[0].Definition == first.Permissions[0].Definition {
		t.Fatalf("changed permission: %+v", next)
	}
}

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
