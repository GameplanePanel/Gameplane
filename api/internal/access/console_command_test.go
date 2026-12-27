package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func consoleDelegate(s Snapshot) Snapshot {
	s.PrimaryAdmin = false
	s.allows = []assignment{{
		source: Source{Kind: "direct", ID: "console-user"},
		grants: []sa.Grant{{Action: "server.view"}, {Action: "logs.live"}, {Action: "console.send"}},
	}}
	return s
}

func TestConsoleShortcutRequiresTheCurrentConsoleCredential(t *testing.T) {
	srv, admin, request := installedCommandFixture()
	actor := consoleDelegate(admin)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: actor.UserID})
	gates := srv.Gates(ctx)
	d := actor.Decide(request, gates)
	if d.Status != Permitted || !d.ConsoleShortcut || len(d.Grants) != 1 || d.Grants[0].ID != "console-user" {
		t.Fatalf("missing independent console source: %+v", d)
	}
	if actor.CanTransfer([]sa.Grant{{Action: "actions.run", Selectors: []sa.Selector{request.Selector}}}) {
		t.Fatal("console access became a transferable command grant")
	}
	for _, id := range []string{"actions.run", "server.view", "logs.live", "console.send"} {
		restricted := gates
		restricted.Credential = func(r Request) bool { return r.Action != id && gates.Credential(r) }
		if got := actor.Decide(request, restricted); got.Status == Permitted || got.ConsoleShortcut {
			t.Errorf("shortcut exceeded %s credential boundary: %+v", id, got)
		}
	}
	for name, restricted := range map[string]Gates{
		"mcp":  srv.Gates(auth.WithMCPToken(ctx, 1)),
		"sftp": srv.Gates(auth.WithSFTPCaller(ctx, auth.SFTPCaller{SessionID: 1, Cluster: srv.Target.Cluster})),
	} {
		if got := actor.Decide(request, restricted); got.Status == Permitted || got.ConsoleShortcut {
			t.Errorf("%s credential ran a shortcut: %+v", name, got)
		}
	}
}

func TestConsoleShortcutPreviewIdentifiesTransportAndExactBlock(t *testing.T) {
	srv, admin, _ := installedCommandFixture()
	delete(srv.templateSpec, "rcon")
	srv.templateSpec["consoleMode"] = "pty"
	srv.templateSpec["capabilities"] = map[string]any{"actions": []any{
		map[string]any{"id": "custom", "command": "AdjustArena --south"},
		map[string]any{"id": "other", "command": "Players"},
	}}
	actor := consoleDelegate(admin)
	gates := srv.Gates(auth.WithUser(t.Context(), &auth.User{ID: actor.UserID}))
	custom := srv.Request("actions.run", sa.Selector{ActionID: "custom"}, Projection("actions.run"))
	blocked := actor
	blocked.blocks = []block{{id: "hold", action: "actions.run", selectors: []sa.Selector{custom.Selector}}}
	var requests []Request
	for _, r := range PreviewRequests(actor, blocked, gates) {
		if r.Action == "actions.run" || r.Action == "console.send" {
			requests = append(requests, r)
		}
	}
	changes := Preview(actor, blocked, requests, gates)
	if len(changes) != 3 {
		t.Fatalf("want one console and two exact commands: %+v", requests)
	}
	for _, c := range changes {
		r := c.After.Request
		if c.Before.Status != Permitted || c.Before.ConsoleShortcut != (r.Action == "actions.run") {
			t.Fatalf("incorrect authority before Block: %+v", c.Before)
		}
		if r == custom {
			if c.After.Status != Denied || len(c.After.Blocks) != 1 || c.After.Blocks[0].ID != "hold" {
				t.Fatalf("matched shortcut lost its Block in preview: %+v", c.After)
			}
			continue
		}
		if r.Action == "console.send" && r.Operation.Name != "/ws/servers/{name}/console-pty" {
			t.Errorf("preview used the wrong transport: %+v", r)
		}
		if c.After.Status != Permitted || c.After.ConsoleShortcut != c.Before.ConsoleShortcut {
			t.Fatalf("exact Block affected an independent command or raw input: %+v", c.After)
		}
	}
}

func TestConsoleShortcutCannotSupplyModerationOrTrustTemplateHints(t *testing.T) {
	srv, admin, _ := installedCommandFixture()
	source := map[string]any{
		"id": "native", "command": "kick {{.Params.player}}", "consoleShortcut": true, "moderation": "ban",
		"params": []any{map[string]any{"name": "player", "type": "string"}},
	}
	srv.templateSpec["capabilities"] = map[string]any{"actions": []any{source}}
	tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": srv.templateSpec}}
	tmpl.SetUID("t")
	controller := true
	tmpl.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion: "gameplane.local/v1alpha1", Kind: "Module", Name: "fixture", UID: "m", Controller: &controller,
	}})
	actor := consoleDelegate(admin)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: actor.UserID})
	if got := actor.MappedModeration(srv, "players.kick"); got != "" {
		t.Fatalf("shortcut became a Players implementation: %s", got)
	}
	for _, allowed := range []bool{true, false} {
		if !allowed {
			actor.blocks = []block{{action: "players.kick"}}
		}
		projected := (Binding{Server: srv, Snapshot: actor}).WithControlHints(ctx, tmpl)
		actions, _, err := unstructured.NestedSlice(projected.Object, "spec", "capabilities", "actions")
		if err != nil || len(actions) != 1 {
			t.Fatalf("missing catalog action: %v", err)
		}
		row := actions[0].(map[string]any)
		if (row["consoleShortcut"] == true) != allowed || row["moderation"] != nil {
			t.Fatalf("allowed=%v, trusted a forged hint or lost authorized shortcut: %+v", allowed, row)
		}
	}
	if source["consoleShortcut"] != true || source["moderation"] != "ban" {
		t.Fatal("projection mutated the source template")
	}
}
