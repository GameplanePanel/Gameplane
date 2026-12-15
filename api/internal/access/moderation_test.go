package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestCommonModerationUsesOnlyCurrentReviewedImplementation(t *testing.T) {
	command := map[string]any{"id": "remove-from-game", "command": "kick {{.Params.player}}"}
	srv := Server{Target: target("arena"), image: "image", dataRoot: "/data", templateSpec: map[string]any{"rcon": map[string]any{"protocol": "source"}, "capabilities": map[string]any{"actions": []any{command}}}}
	srv.Target.Template = "origin"
	mapping := srv.Request("actions.run", sa.Selector{ActionID: "remove-from-game"}, Projection("actions.run"))
	s := Snapshot{enabled: true, UserID: 2, Target: srv.Target, allows: []assignment{{grants: []sa.Grant{{Action: "server.view"}, {Action: "players.kick"}, {Action: "players.roster"}}}}, approved: map[string]approved{"permission": {grant: sa.Grant{Action: "actions.run", Selectors: []sa.Selector{mapping.Selector}}}}}
	g := srv.Gates(t.Context())
	g.Credential = func(Request) bool { return true }
	req := Request{Action: "players.kick", Operation: Projection("players.kick")}
	if d := s.Decide(req, g); d.Status != Permitted {
		t.Fatal(d)
	}
	if d := s.Decide(mapping, g); d.Status == Permitted {
		t.Fatal("common grant also granted independent named command")
	}
	if d := s.Decide(Request{Action: "players.ban", Operation: Projection("players.ban")}, g); d.Status == Permitted {
		t.Fatal("kick activated ban")
	}
	for _, id := range []string{"server.view", "players.roster", "players.kick", "actions.run"} {
		s.blocks = []block{{action: id}}
		if d := s.Decide(req, g); d.Status == Permitted {
			t.Fatalf("command bypassed %s", id)
		}
	}
	s.blocks = nil
	s.approved = nil
	if d := s.Decide(req, g); d.Status != Unavailable {
		t.Fatalf("withdrawn mapping: %+v", d)
	}
}

func TestModuleSettingsAndActiveModLoader(t *testing.T) {
	srv := Server{Target: Target{Template: "local"}, templateSpec: map[string]any{
		"versions":     []any{map[string]any{"id": "vanilla"}, map[string]any{"id": "plugins", "loader": "paper"}},
		"configSchema": []any{map[string]any{"name": "COUNT", "type": "int", "min": int64(1), "max": int64(8)}, map[string]any{"name": "PWD", "type": "password", "target": "file"}},
		"capabilities": map[string]any{"mods": map[string]any{"loaders": map[string]any{"paper": map[string]any{"path": "plugins"}}}},
	}}
	if srv.ValidVersion("later") || !srv.ValidVersion("plugins") || !srv.SecretSetting("PWD") || srv.ValidSettingValue("environment", "PWD", "hidden") || srv.ValidSettingValue("game", "COUNT", "9") || !srv.ValidSettingValue("game", "COUNT", "8") {
		t.Fatal("incorrect active schema or version")
	}
	srv.Object = &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"version": "vanilla"}}}
	if srv.contentAvailable("content.upload") {
		t.Fatal("vanilla loader has no mod directory")
	}
	_ = unstructured.SetNestedField(srv.Object.Object, "plugins", "spec", "version")
	if !srv.contentAvailable("content.upload") {
		t.Fatal("selected loader missing")
	}
}

func TestRawEffectiveTemplateUsesApprovedControlHintsWithoutMutation(t *testing.T) {
	ctx := auth.WithUser(t.Context(), &auth.User{ID: 1})
	cmd := map[string]any{"id": "button", "command": "kick {{.Params.player}}", "moderation": "ban"}
	env := map[string]any{"refEnv": "PACK", "mode": "deps"}
	deps := map[string]any{"mode": "env"}
	providers := []any{
		map[string]any{"provider": "ftb", "modpacks": env},
		map[string]any{"provider": "thunderstore", "modpacks": deps},
	}
	spec := map[string]any{"rcon": map[string]any{"protocol": "source"}, "capabilities": map[string]any{
		"actions": []any{cmd, map[string]any{"id": "unknown", "command": "unknown", "moderation": "kick"}},
		"mods":    map[string]any{"registry": map[string]any{"providers": providers}},
	}}
	field := map[string]any{"name": "log-level", "contentControl": "modpack"}
	spec["configSchema"] = []any{field}
	srv := Server{Target: target("arena"), image: "image", dataRoot: "/data", templateSpec: spec}
	srv.Target.Template = "origin"
	sel := srv.Request("actions.run", sa.Selector{ActionID: "button"}, Projection("actions.run")).Selector
	b := Binding{Server: srv, Snapshot: Snapshot{enabled: true, PrimaryAdmin: true, UserID: 1, Target: srv.Target, approved: map[string]approved{
		"permission": {grant: sa.Grant{Action: "actions.run", Selectors: []sa.Selector{sel}}},
	}}}
	tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	hint := func(source *unstructured.Unstructured, want string) {
		t.Helper()
		got := b.WithControlHints(ctx, source)
		config, _, err := unstructured.NestedSlice(got.Object, "spec", "configSchema")
		if err != nil || len(config) != 1 || field["contentControl"] != "modpack" ||
			config[0].(map[string]any)["contentControl"] != nil || config[0].(map[string]any)["name"] != "log-level" {
			t.Fatalf("raw configuration retained a spoofed marker or changed the original source: %v %v", config, err)
		}
		actions, _, err := unstructured.NestedSlice(got.Object, "spec", "capabilities", "actions")
		if err != nil || len(actions) != 2 {
			t.Fatal(actions, err)
		}
		for i, raw := range actions {
			row := raw.(map[string]any)
			effect, ok := row["moderation"].(string)
			if i == 0 && (effect != want || ok != (want != "")) || i != 0 && ok || row["command"] == nil {
				t.Fatalf("unexpected command projection: %v", row)
			}
		}
		rows, _, err := unstructured.NestedSlice(got.Object, "spec", "capabilities", "mods", "registry", "providers")
		if err != nil || len(rows) != 2 {
			t.Fatal(rows, err)
		}
		for i, mode := range []string{"env", "deps"} {
			pack := rows[i].(map[string]any)["modpacks"].(map[string]any)
			if pack["mode"] != mode || i == 0 && pack["refEnv"] != "PACK" {
				t.Fatal(pack)
			}
		}
		if env["mode"] != "deps" || deps["mode"] != "env" || cmd["moderation"] != "ban" {
			t.Fatal("display hints changed the effective template")
		}
	}
	hint(tmpl, "kick")
	changed := tmpl.DeepCopy()
	if err := unstructured.SetNestedField(changed.Object, "cli", "spec", "rcon", "protocol"); err != nil {
		t.Fatal(err)
	}
	hint(changed, "")
	b.Snapshot.blocks = []block{{action: "players.kick"}}
	hint(tmpl, "")
	b.Snapshot.blocks = nil
	b.Snapshot.approved = nil
	hint(tmpl, "")
}
