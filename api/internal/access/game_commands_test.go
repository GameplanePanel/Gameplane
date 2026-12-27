package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/validator"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestReviewedSlashCommandStillNeedsCanonicalPermissionAndCurrentDefinition(t *testing.T) {
	f := inventoryPolicy(t)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	const kick = "/kick {{.Params.player}} {{.Params.reason}}"
	action := map[string]any{"id": "remove", "command": kick, "params": []any{
		map[string]any{"name": "player", "type": "string", "required": true},
		map[string]any{"name": "reason", "type": "string"},
	}}
	spec := map[string]any{
		"game": "factorio", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{
			"actions": []any{action},
			"players": map[string]any{"list": map[string]any{"command": "/players online"}},
		},
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "remove", "action": "actions.run", "selector": map[string]any{"actionId": "remove"}},
		}},
	}
	srv := Server{Target: target("factory"), image: "image", dataRoot: "/data", templateSpec: spec}
	srv.Target.Template = "verified/factorio"
	resolve := func() sa.Candidate {
		t.Helper()
		c, ok := validator.EffectiveAccess(srv.Target.Template, spec, srv.image, srv.dataRoot)
		if !ok || len(c.Permissions) != 1 {
			t.Fatalf("failed to resolve reviewed mapping: %+v", c)
		}
		srv.Target.Definitions = map[string]string{"remove": c.Permissions[0].Definition}
		return c
	}
	before := resolve()
	f.saveMapping(f.nextMapping(before, 1))
	f.direct(srv.Target, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "players.roster"}, sa.Grant{Action: "players.kick"},
		sa.Grant{Action: "actions.run", TemplatePermission: &sa.PermissionReference{
			Template: srv.Target.Template, ID: "remove", Definition: srv.Target.Definitions["remove"],
		}})
	decide := func(s Snapshot) Decision {
		request := srv.Request("actions.run", sa.Selector{ActionID: "remove"}, Projection("actions.run"))
		return s.Decide(request, srv.Gates(ctx))
	}
	live := f.snap(srv.Target)
	if d := decide(live); d.Status != Permitted {
		t.Fatal(d)
	}
	for _, id := range []string{"server.view", "actions.run", "players.kick", "players.roster"} {
		blocked := live
		blocked.blocks = []block{{action: id}}
		if d := decide(blocked); d.Status == Permitted {
			t.Fatalf("reviewed command bypassed %s: %+v", id, d)
		}
	}
	// Changing the effect on the same selector retires the old authority.
	// Reverting the template cannot clear the observed suspension.
	action["command"] = "/ban {{.Params.player}} {{.Params.reason}}"
	resolve()
	changed := f.snap(srv.Target)
	if len(changed.Mismatches) != 1 || changed.Mismatches[0] != (Suspension{Permission: "remove", Epoch: 1}) || decide(changed).Status == Permitted {
		t.Fatalf("changed command reused its kick approval: %+v", changed.Mismatches)
	}
	action["command"] = kick
	resolve()
	if d := decide(f.snap(srv.Target)); d.Status == Permitted {
		t.Fatal("rollback cleared an observed suspension")
	}
	f.saveMapping(f.nextMapping(before, 2))
	if d := decide(f.snap(srv.Target)); d.Status != Permitted {
		t.Fatalf("explicit reapproval of the original command failed: %+v", d)
	}
}

func TestModuleGameplayActionNeedsCurrentApprovalForDelegation(t *testing.T) {
	f := inventoryPolicy(t)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	action := map[string]any{"id": "start", "command": "mp_warmup_start"}
	srv := Server{
		Target: target("match"), templateUID: "t", moduleUID: "m", image: "image", dataRoot: "/data",
		templateSpec: map[string]any{
			"game": "cs2", "rcon": map[string]any{"protocol": "source"},
			"capabilities": map[string]any{"actions": []any{action}},
			"serverAccess": map[string]any{"permissions": []any{
				map[string]any{"id": "warmup", "action": "actions.run", "selector": map[string]any{"actionId": "start"}},
			}},
		},
	}
	srv.Object = &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"templateRef": map[string]any{"name": "installed"}}}}
	srv.Target.Template = "installation:local/t"
	current, ok := validator.EffectiveAccess(srv.Target.Template, srv.templateSpec, srv.image, srv.dataRoot)
	if !ok || len(current.Permissions) != 1 || current.Permissions[0].Meaning["classified"] != true {
		t.Fatalf("could not propose the installed warmup action: %+v", current)
	}
	srv.Candidate = current
	srv.Target.Definitions = map[string]string{"warmup": current.Permissions[0].Definition}
	// A policy saved before this mapping was classified binds a different
	// authority even when the command text itself has not changed.
	old := current.Permissions[0]
	old.Definition = "pre-classification"
	previous := sa.Candidate{Identity: current.Identity, Permissions: []sa.PermissionDefinition{old}}
	f.saveMapping(f.nextMapping(previous, 1))
	f.direct(srv.Target, "", sa.Grant{Action: "server.view"}, sa.Grant{
		Action: "actions.run", TemplatePermission: &sa.PermissionReference{Template: current.Identity, ID: old.ID, Definition: old.Definition},
	})
	request := srv.Request("actions.run", sa.Selector{ActionID: "start"}, Projection("actions.run"))
	before := f.snap(srv.Target)
	if d := before.Decide(request, srv.Gates(ctx)); d.Status == Permitted || len(before.Mismatches) != 1 {
		t.Fatalf("old permission unexpectedly active: %+v", d)
	}
	f.saveMapping(f.nextMapping(current, 2))
	live := f.snap(srv.Target)
	if d := live.Decide(request, srv.Gates(ctx)); d.Status != Permitted || len(d.Grants) != 1 || d.Grants[0].Permission != old.ID {
		t.Fatalf("reviewed grant with unchanged scope not active: %+v", d)
	}
	stale := request
	stale.Selector.Definition = "previous-implementation"
	if live.Decide(stale, srv.Gates(ctx)).Status == Permitted {
		t.Error("accepted stale dispatch proof")
	}
	blocked := live
	blocked.blocks = []block{{action: "actions.run", selectors: []sa.Selector{stale.Selector}}}
	if blocked.Decide(request, srv.Gates(ctx)).Status == Permitted {
		t.Error("reapproval lifted an action Block")
	}
	gates := srv.Gates(ctx)
	requests := PreviewRequests(before, live, gates)
	found := 0
	for _, change := range Preview(before, live, requests, gates) {
		if change.After.Request.Action != "actions.run" {
			continue
		}
		found++
		if change.After.Request != request || change.Before.Status == Permitted || change.After.Status != Permitted ||
			len(change.After.Grants) != 1 || change.After.Grants[0].Definition != current.Permissions[0].Definition {
			t.Fatalf("preview did not match dispatch and reviewed source: %+v", change)
		}
	}
	if found != 1 {
		t.Fatalf("expected one command transition, got %d", found)
	}
	local := request
	local.Selector.Definition = current.Permissions[0].Definition
	if live.Decide(local, gates).Status == Permitted || Preview(before, live, []Request{local}, gates)[0].After.Status == Permitted {
		t.Error("accepted a permission digest as a dispatch proof")
	}
	other := srv
	other.Target.UID = "other-server"
	if live.Decide(request, other.Gates(ctx)).Status == Permitted {
		t.Error("approved action used a sibling server's gates")
	}
}

func TestNamedCommandRejectsDuplicatesAndUnavailableTransports(t *testing.T) {
	action := map[string]any{"id": "message", "command": "say {{.Params.message}}"}
	caps := map[string]any{"actions": []any{action}}
	spec := map[string]any{"capabilities": caps, "consoleMode": "pty"}
	srv := Server{templateSpec: spec}
	check := func(want bool) {
		t.Helper()
		if effect, ok := srv.NamedCommand("message"); ok != want || effect != "" {
			t.Fatalf("named command supported=%v, effect=%q, want %v", ok, effect, want)
		}
	}
	check(true)
	action["transport"] = "rcon"
	check(false)
	spec["rcon"] = map[string]any{"protocol": "source"}
	check(true)
	caps["actions"] = []any{action, action}
	check(false)
}
