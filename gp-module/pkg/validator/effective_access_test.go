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

func TestEffectiveTemplateAccessRequiresInstalledSource(t *testing.T) {
	spec := map[string]any{"game": "cs2", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{
			map[string]any{"id": "pause-match", "command": "mp_pause_match"},
			map[string]any{"id": "resume-match", "command": "mp_unpause_match"},
		}}}
	candidate := func(installed bool, wantCount int, valid bool) sa.Candidate {
		t.Helper()
		c, ok := EffectiveTemplateAccess("installation:local/t", spec, "image", "/data", installed)
		if ok != valid || len(c.QuickActions) != wantCount {
			t.Fatalf("installed=%v: reviewable=%v candidate=%+v", installed, ok, c)
		}
		return c
	}
	candidate(false, 0, true)
	candidate(true, 2, true)
	permission := map[string]any{"id": "pause", "action": "actions.run", "selector": map[string]any{"actionId": "pause-match"}}
	spec["serverAccess"] = map[string]any{"permissions": []any{permission}}
	declared := candidate(true, 1, true)
	if len(declared.Permissions) != 1 || declared.Permissions[0].ID != "pause" || declared.QuickActions[0].ID != "quick:resume-match" {
		t.Fatalf("declared action offered twice: %+v", declared)
	}
	if len(candidate(false, 0, true).Permissions) != 1 {
		t.Fatal("manual template lost its own declarations")
	}
	permission["id"] = "quick:pause-match"
	candidate(true, 0, false)
	spec["serverAccess"] = map[string]any{"quickActions": []any{permission}}
	candidate(true, 0, false)
	if c, err := sa.TemplateCandidate("installation:local/t", spec, "image", "/data"); err != nil || len(c.QuickActions) > 0 {
		t.Fatalf("untrusted template supplied its own panel choices: %+v (%v)", c, err)
	}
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
