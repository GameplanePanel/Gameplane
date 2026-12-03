package access

import (
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestNamedActionChecksExactReviewedEffectAndPostBlockViews(t *testing.T) {
	p := map[string]any{"id": "discipline", "command": "/ban {{.Params.player}} {{.Params.reason}}"}
	server := Server{image: "image", dataRoot: "/data", Target: target("game"), templateSpec: map[string]any{"rcon": map[string]any{"protocol": "source"}, "capabilities": map[string]any{"actions": []any{p}, "players": map[string]any{"banList": map[string]any{"command": "banlist"}}}}}
	server.Target.Template = "origin"
	selector := server.Request("actions.run", sa.Selector{ActionID: "discipline"}, Projection("actions.run"))
	s := Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: server.Target, approved: map[string]approved{"discipline": {grant: sa.Grant{Action: "actions.run", Selectors: []sa.Selector{selector.Selector}}}}}
	gates := server.Gates(t.Context())
	gates.Credential = func(Request) bool { return true }
	if d := s.Decide(selector, gates); d.Status != Permitted {
		t.Fatal(d)
	}
	for _, blockID := range []string{"players.ban", "players.bans", "server.view"} {
		s.blocks = []block{{action: blockID}}
		if d := s.Decide(selector, gates); d.Status == Permitted {
			t.Fatalf("named action bypassed %s", blockID)
		}
	}
	s.blocks = nil
	s.approved = nil
	if d := s.Decide(selector, gates); d.Status != Unavailable {
		t.Fatal(d)
	}
	p["command"] = "unknown"
	if _, ok := server.NamedCommand("discipline"); ok {
		t.Fatal("changed command classified from button ID")
	}
}
