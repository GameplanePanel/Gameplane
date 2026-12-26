package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"github.com/GameplanePanel/gameplane/gp-module/pkg/validator"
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
