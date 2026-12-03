package access

import (
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestKickOnlyModuleDoesNotOfferBan(t *testing.T) {
	server := Server{Target: target("arena"), templateSpec: map[string]any{
		"rcon":         map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"players": map[string]any{"kick": "kick {player}"}},
	}}
	snapshot := Snapshot{enabled: true, UserID: 1, Target: server.Target, PrimaryAdmin: true}
	gates := server.Gates(t.Context())
	gates.Credential = func(Request) bool { return true }
	for id, want := range map[string]string{"players.kick": Permitted, "players.ban": Unavailable} {
		r := req(id)
		d := Preview(snapshot, snapshot, []Request{r}, gates)[0]
		if d.After.Status != want || snapshot.Decide(r, gates).Status != want {
			t.Fatalf("%s: %+v", id, d)
		}
	}
}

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
	blocked := s
	blocked.blocks = []block{{action: "players.ban", id: "moderation-block"}}
	ban := req("players.ban")
	raw := req("console.send")
	for i, d := range Preview(s, blocked, []Request{selector, ban, raw}, gates) {
		want := Denied
		if i == 2 {
			want = Permitted
		}
		if d.After.Status != want || blocked.Decide(d.After.Request, gates).Status != want {
			t.Fatalf("moderation and raw console did not remain independent: %+v", d)
		}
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
