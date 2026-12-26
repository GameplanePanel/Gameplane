package access

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	server.templateSpec["image"] = "registry.example/private/image"
	server.Target.Template = "origin"
	selector := server.Request("actions.run", sa.Selector{ActionID: "discipline"}, Projection("actions.run"))
	s := Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: server.Target, approved: map[string]approved{"discipline": {grant: sa.Grant{Action: "actions.run", Selectors: []sa.Selector{selector.Selector}}}}}
	gates := server.Gates(t.Context())
	gates.Credential = func(Request) bool { return true }
	if d := s.Decide(selector, gates); d.Status != Permitted {
		t.Fatal(d)
	}
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	server.Object = &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"templateRef": map[string]any{"name": "installed"}}}}
	display := func(snapshot Snapshot) string {
		t.Helper()
		raw, err := json.Marshal(server.DisplayTemplate(ctx, snapshot))
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if result := display(s); !strings.Contains(result, "discipline") || !strings.Contains(result, `"moderation":"ban"`) || strings.Contains(result, ".Params") || strings.Contains(result, "registry.example") {
		t.Fatalf("named action display: %s", result)
	}
	blocked := s
	blocked.blocks = []block{{action: "players.ban", id: "moderation-block"}}
	if result := display(blocked); strings.Contains(result, "discipline") || strings.Contains(result, "moderation") {
		t.Fatalf("blocked action displayed: %s", result)
	}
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

func TestReviewedVintageStoryStatsRequiresAnonymousCount(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	action := map[string]any{"id": "server-stats", "command": "stats"}
	server := Server{Object: &unstructured.Unstructured{}, Target: target("game"), image: "image", dataRoot: "/data", templateSpec: map[string]any{
		"game": "vintage-story", "rcon": map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{action}},
	}}
	server.Target.Template = "origin"
	request := server.Request("actions.run", sa.Selector{ActionID: "server-stats"}, Projection("actions.run"))
	command := sa.Grant{Action: request.Action, Selectors: []sa.Selector{request.Selector}}
	s := Snapshot{enabled: true, UserID: 1, Target: server.Target, PrimaryAdmin: true}
	check := func(want string) {
		t.Helper()
		gates := server.Gates(ctx)
		preview := Preview(s, s, []Request{request}, gates)[0].After
		decision := s.Decide(request, gates)
		rows, _, err := unstructured.NestedSlice(server.DisplayTemplate(ctx, s), "spec", "capabilities", "actions")
		if decision.Status != want || preview.Status != want || err != nil || (len(rows) == 1) != (want == Permitted) {
			t.Fatalf("want %s, decision %+v preview %+v display %v %v", want, decision, preview, rows, err)
		}
	}
	check(Unavailable)
	s.approved = map[string]approved{"stats": {grant: command}}
	check(Permitted)
	s.PrimaryAdmin = false
	s.allows = []assignment{{grants: []sa.Grant{{Action: "server.view"}, command}}}
	check(Denied)
	s.allows[0].grants = append(s.allows[0].grants, sa.Grant{Action: "players.count"})
	check(Permitted)
	for _, id := range []string{"players.count", "server.view", "actions.run"} {
		s.blocks = []block{{action: id}}
		check(Denied)
	}
	s.blocks = []block{{action: "players.roster"}, {action: "console.send"}}
	check(Permitted)
	action["id"] = "other"
	if _, ok := server.NamedCommand("other"); ok {
		t.Fatal("stats approved under an unclassified action ID")
	}
}

func TestDisplayModerationComesOnlyFromApprovedCommand(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	for _, tc := range []struct{ command, want string }{
		{"kick {{.Params.player}}", "kick"},
		{"ban {{.Params.player}}", "ban"},
		{"pardon {{.Params.player}}", "unban"},
		{"say {{.Params.message}}", ""},
	} {
		action := map[string]any{"id": "kick", "command": tc.command, "moderation": "ban"}
		s := Server{Object: &unstructured.Unstructured{}, image: "image", dataRoot: "/data", Target: target("game"), templateSpec: map[string]any{
			"rcon": map[string]any{"protocol": "source"}, "capabilities": map[string]any{
				"actions": []any{action}, "players": map[string]any{"banList": map[string]any{"command": "banlist"}},
			},
		}}
		s.Target.Template = "origin"
		sel := s.Request("actions.run", sa.Selector{ActionID: "kick"}, Projection("actions.run")).Selector
		snap := Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: s.Target, approved: map[string]approved{
			"kick": {grant: sa.Grant{Action: "actions.run", Selectors: []sa.Selector{sel}}},
		}}
		display := s.DisplayTemplate(ctx, snap)
		rows, _, err := unstructured.NestedSlice(display, "spec", "capabilities", "actions")
		if err != nil || len(rows) != 1 {
			t.Fatalf("command %q: %v %v", tc.command, rows, err)
		}
		row := rows[0].(map[string]any)
		if got, present := row["moderation"].(string); got != tc.want || present != (tc.want != "") || row["command"] != nil {
			t.Fatalf("command %q: %v", tc.command, row)
		}
	}
}

func TestDisplayGameLogRequiresAValidPathAndCurrentGrant(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	server := Server{Target: target("arena"), Object: &unstructured.Unstructured{}, dataRoot: "/data"}
	for _, action := range []string{"logs.live", "logs.history", "logs.download"} {
		t.Run(action, func(t *testing.T) {
			s := Snapshot{enabled: true, UserID: 1, Target: server.Target, allows: []assignment{{grants: []sa.Grant{
				{Action: "server.view"}, {Action: action},
			}}}}
			check := func(path any, want bool) {
				t.Helper()
				server.templateSpec = map[string]any{"logPath": path, "hasGameLog": true}
				projection := server.DisplayTemplate(ctx, s)
				spec := projection["spec"].(map[string]any)
				enabled, present := spec["hasGameLog"]
				if _, leaked := spec["logPath"]; leaked || present != want || present && enabled != true {
					t.Fatalf("unexpected game log projection for %v: %v", path, spec)
				}
			}
			for _, invalid := range []any{"", " ", "/data", "../other/hidden.log", "/data-neighbor/server.log", ".", nil, true} {
				check(invalid, false)
			}
			check("/data/logs/game.log", true)
			check("logs/game.log", true)
			s.blocks = []block{{id: "deny-source", action: action}}
			check("logs/game.log", false)
		})
	}
}

func TestDisplayedModpackModeDisclosesNoProviderSettings(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	providers := []any{
		map[string]any{"provider": "ftb", "modpacksOnly": true, "modpacks": map[string]any{"refEnv": "PRIVATE_PACK", "apiKeyEnv": "PRIVATE_KEY", "mode": "deps", "env": []any{map[string]any{"name": "PRIVATE_ENV", "value": "secret"}}}},
		map[string]any{"provider": "thunderstore", "modpacks": map[string]any{"mode": "env"}},
		map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": ""}},
		map[string]any{"provider": "github", "github": map[string]any{"owner": "private-user"}},
		map[string]any{"modpacks": map[string]any{"refEnv": "PRIVATE_BAD"}},
	}
	registry := map[string]any{"providers": providers}
	server := Server{Object: &unstructured.Unstructured{}, Target: target("game"), templateSpec: map[string]any{
		"capabilities": map[string]any{"mods": map[string]any{"registry": registry}},
	}}
	s := Snapshot{enabled: true, UserID: 1, Target: server.Target, allows: []assignment{{grants: []sa.Grant{{Action: "server.view"}, {Action: "content.view"}}}}}
	display := func() string {
		t.Helper()
		data, err := json.Marshal(server.DisplayTemplate(ctx, s))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	const want = `"providers":[{"modpacks":{"mode":"env"},"modpacksOnly":true,"provider":"ftb"},{"modpacks":{"mode":"deps"},"provider":"thunderstore"},{"modpacks":{"mode":"deps"},"provider":"modrinth"},{"provider":"github"}]`
	if got := display(); !strings.Contains(got, want) || strings.Contains(got, "PRIVATE") || strings.Contains(got, "secret") {
		t.Fatalf("provider projection: %s", got)
	}
	s.blocks = []block{{action: "content.view"}}
	if got := display(); strings.Contains(got, "providers") || strings.Contains(got, "mods") {
		t.Fatalf("blocked registry displayed: %s", got)
	}
	s.blocks = nil
	registry["providers"] = append(providers, providers[0])
	if got := display(); strings.Contains(got, "ftb") {
		t.Fatalf("ambiguous provider displayed: %s", got)
	}
}

func TestContentAvailabilityMatchesProviderInstallMode(t *testing.T) {
	env := map[string]any{"provider": "ftb", "modpacksOnly": true, "modpacks": map[string]any{"refEnv": "PACK"}}
	deps := map[string]any{"provider": "thunderstore", "modpacksOnly": true, "modpacks": map[string]any{}}
	plain := map[string]any{"provider": "modrinth"}
	for _, tc := range []struct {
		name                     string
		providers                []any
		browse, mods, packs, ids bool
	}{
		{"environment packs only", []any{env}, true, false, true, false},
		{"dependency packs", []any{deps}, true, true, false, false},
		{"single mods", []any{plain}, true, true, false, false},
		{"mixed", []any{env, plain}, true, true, true, false},
		{"id list independent", []any{env}, true, true, true, true},
		{"ambiguous", []any{env, env}, false, false, false, false},
		{"malformed", []any{"missing object", map[string]any{}}, false, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mods := map[string]any{"path": "mods", "registry": map[string]any{"providers": tc.providers}}
			if tc.ids {
				mods["idList"] = map[string]any{"env": "MODS"}
			}
			s := Server{Object: &unstructured.Unstructured{}, templateSpec: map[string]any{"capabilities": map[string]any{"mods": mods}}}
			for action, want := range map[string]bool{
				"content.view": true, "content.browse": tc.browse,
				"content.install": tc.mods, "content.update": tc.mods,
				"content.packInstall": tc.packs, "content.packReplace": tc.packs,
				"content.packRemove": true,
			} {
				if got := s.contentAvailable(action); got != want {
					t.Errorf("%s = %t, want %t", action, got, want)
				}
			}
		})
	}
}
