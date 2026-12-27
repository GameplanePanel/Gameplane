package access

import (
	"encoding/json"
	"slices"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func checkDirectHandoff(t *testing.T, actor Snapshot, selection sa.Grant, needed []sa.Grant) {
	t.Helper()
	change := []sa.Grant{selection}
	check := func(label string, s Snapshot, want bool) {
		t.Helper()
		if s.CanTransfer(change) != want || s.CanRemove(change) != want {
			t.Fatalf("%s %s: expected handoff and removal allowed=%v", selection.TemplatePermission.ID, label, want)
		}
	}
	check("all prerequisites", actor, true)
	for _, dep := range needed {
		held := actor
		held.blocks = []block{{action: dep.Action}}
		check("blocked "+dep.Action, held, false)
		missing := actor
		missing.allows = slices.Clone(actor.allows)
		for i, source := range actor.allows {
			missing.allows[i].grants = slices.DeleteFunc(slices.Clone(source.grants), func(g sa.Grant) bool { return g.Action == dep.Action })
		}
		check("missing "+dep.Action, missing, false)
	}
	actor.Target.effectivePermissions = nil
	check("missing live definition", actor, false)
}

func TestDelegatingMetricUsesLiveDefinitionAndStoredScopeReview(t *testing.T) {
	f := inventoryPolicy(t)
	ctx := t.Context()
	const id = "online"
	spec := map[string]any{
		"game": "minecraft-java", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"status": map[string]any{"metrics": []any{map[string]any{
			"id": id, "command": "list", "regex": "There are (?P<value>\\d+) of a max",
		}}}},
		"serverAccess": map[string]any{"permissions": []any{map[string]any{
			"id": id, "action": "metrics.view", "selector": map[string]any{"field": id},
		}}},
	}
	c, err := sa.TemplateCandidate("verified", spec, "image", "/data")
	if err != nil || len(c.Permissions) != 1 {
		t.Fatalf("build metric candidate: %v", err)
	}
	d := c.Permissions[0]
	p, err := emptyPublication(c.Identity).Propose(c, PublicationChange{Operation: "approve"}, 1)
	if err != nil || !slices.Equal(p.requirements[id], []string{"server.view", "players.count"}) {
		t.Fatalf("missing count prerequisite: %v, %v", p.requirements, err)
	}
	live := target("game")
	live.Template, live.Definitions = c.Identity, map[string]string{id: d.Definition}
	live.effectivePermissions = c.AllPermissions()
	choice := sa.Grant{Action: d.Action, TemplatePermission: &sa.PermissionReference{Template: c.Identity, ID: id, Definition: d.Definition}}
	needed := []sa.Grant{{Action: "server.view"}, {Action: "players.count"}}
	// Simulate a beta publication with only the original reviewed mapping.
	p.requirements = nil
	f.saveMapping(p, live)
	f.direct(live, "", append(slices.Clone(needed), choice)...)
	checkDirectHandoff(t, f.snap(live), choice, needed)
	scopeChecks := func(want bool) {
		t.Helper()
		var policy ScopeTemplates
		out, complete, err := policy.Expand(ctx, f.replica.DB, "staff", []sa.Grant{choice})
		if err != nil || !complete || len(out) != 1 || out[0].Action != "metrics.view" {
			t.Fatalf("resolution changed the assigned grants: %+v, %v", out, err)
		}
		checks, verified, err := policy.EffectChecks(ctx, f.replica.DB, out[0])
		if err != nil || verified != want || want && (len(checks) != 1 || checks[0].Action != "players.count") {
			t.Fatalf("scope verified=%v want=%v, checks=%v, err=%v", verified, want, checks, err)
		}
	}
	scopeChecks(false)
	refreshed, err := p.Propose(c, PublicationChange{Operation: "reapprove", ID: id}, 2)
	if err != nil || len(p.requirements) != 0 {
		t.Fatalf("refresh affected the existing review: %v", err)
	}
	f.saveMapping(refreshed, live)
	scopeChecks(true)
	checkDirectHandoff(t, f.snap(live), choice, needed)
}

func TestStoredScopeRequirementsRejectInvalidAuthority(t *testing.T) {
	srv, _, _ := installedCommandFixture()
	c := quickCandidate(t, srv)
	id := c.QuickActions[0].ID
	p, err := emptyPublication(c.Identity).Propose(c, PublicationChange{Operation: "publish-permission", ID: id}, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []map[string][]string{
		{"unknown": {"server.view"}},
		{id: {"players.kick"}},
		{id: {"server.view", "unknown"}},
		{id: {"server.view", "files.write"}},
	} {
		data, err := json.Marshal(storedPublication{Publication: p, Requirements: invalid})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodePublication(c.Identity, string(data)); err == nil {
			t.Fatalf("accepted invalid scope prerequisites: %v", invalid)
		}
	}
}
