package access

import (
	"testing"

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
