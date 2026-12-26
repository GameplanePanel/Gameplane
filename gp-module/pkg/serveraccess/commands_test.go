package serveraccess

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"testing"
)

func commandCandidate(t *testing.T, spec, cmd map[string]any) PermissionDefinition {
	t.Helper()
	input := maps.Clone(spec)
	input["capabilities"] = map[string]any{"actions": []any{cmd}}
	input["serverAccess"] = map[string]any{"permissions": []any{
		map[string]any{"id": "control", "action": "actions.run", "selector": map[string]any{"actionId": cmd["id"]}},
	}}
	c, err := TemplateCandidate("verified", input, "image", "/data")
	if err != nil || len(c.Permissions) != 1 {
		t.Fatalf("unexpected command declaration: %+v, %v", c, err)
	}
	return c.Permissions[0]
}

func TestCommandFlagsMustBeBooleanOnEveryReviewPath(t *testing.T) {
	cmd := map[string]any{"id": "pause", "command": "mp_pause_match"}
	spec := map[string]any{
		"rcon":         map[string]any{"protocol": "source"},
		"capabilities": map[string]any{"actions": []any{cmd}},
		"serverAccess": map[string]any{"permissions": []any{
			map[string]any{"id": "pause", "action": "actions.run", "selector": map[string]any{"actionId": "pause"}},
		}},
	}
	selector := Selector{ActionID: "pause"}
	for _, flag := range []string{"confirm", "danger"} {
		for _, value := range []any{nil, "true", int64(1), []any{"private"}, map[string]any{"unexpected": "private"}} {
			cmd[flag] = value
			if c, err := TemplateCandidate("verified", spec, "image", "/data"); err == nil ||
				len(c.Permissions) != 1 || c.Permissions[0].Meaning != nil {
				t.Fatalf("review accepted %s of type %T", flag, value)
			}
			if digest, err := BundledDefinition(spec, "image", "/data", "actions.run", selector); err == nil || digest != "" {
				t.Fatalf("bundled selector accepted %s of type %T", flag, value)
			}
			if ClassifyNamedCommand(spec, cmd).Supported {
				t.Fatalf("dispatch accepted %s of type %T", flag, value)
			}
		}
		var reviewed, bundled string
		for _, enabled := range []bool{true, false} {
			cmd[flag] = enabled
			p := commandCandidate(t, spec, cmd)
			if _, exposed := p.Meaning["confirm"]; exposed || p.Meaning["danger"] != cmd["danger"] || !ClassifyNamedCommand(spec, cmd).Supported {
				t.Fatalf("unexpected preview or dispatch for %s=%v", flag, enabled)
			}
			digest, err := BundledDefinition(spec, "image", "/data", "actions.run", selector)
			if err != nil || digest == "" || digest == bundled || p.Definition == "" || p.Definition == reviewed {
				t.Fatalf("review failed to bind %s=%v on both paths: %v", flag, enabled, err)
			}
			reviewed, bundled = p.Definition, digest
		}
		delete(cmd, flag)
	}
}

func TestCommandReviewAndDispatchAgree(t *testing.T) {
	for _, tc := range []struct {
		command, effect string
		view            string
	}{
		{"mp_pause_match", "", ""},
		{"mp_unpause_match", "", ""},
		{`say "{{.Params.message}}"`, "", ""},
		{"say {{.Params.message}}", "", ""},
		{"save-all flush", "", ""},
		{"AdminBroadcast {{.Params.message}}", "", ""},
		{"shutdown {{.Params.seconds}} {{.Params.message}}", "power.restart", ""},
		{"kick {{.Params.player}}", "players.kick", "players.roster"},
		{"/kick {{.Params.player}} {{.Params.reason}}", "players.kick", "players.roster"},
		{"ban {{.Params.player}}", "players.ban", "players.bans"},
		{"/ban {{.Params.player}} {{.Params.reason}}", "players.ban", "players.bans"},
		{"pardon {{.Params.player}}", "players.unban", "players.bans"},
		{"/unban {{.Params.player}}", "players.unban", "players.bans"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			action := map[string]any{"id": "button", "command": tc.command}
			spec := map[string]any{"rcon": map[string]any{"protocol": "source"}}
			m := ClassifyNamedCommand(spec, action)
			if !m.Supported || m.Effect != tc.effect || m.Transport != "rcon" {
				t.Fatalf("unexpected command mapping %+v", m)
			}
			p := commandCandidate(t, spec, action)
			required := []string{"server.view"}
			for _, id := range []string{tc.effect, tc.view} {
				if id != "" {
					required = append(required, id)
				}
			}
			got, _ := p.Meaning["requires"].([]string)
			if !slices.Equal(got, required) || p.Meaning["transport"] != "rcon" || p.Meaning["classified"] != true {
				t.Fatalf("incorrect preview %+v, want prerequisites %v", p.Meaning, required)
			}
		})
	}
}

func TestCommandReviewPreservesApprovedBindings(t *testing.T) {
	// Frozen definition inputs from before the shared classifier. Changing
	// the public preview alone must not suspend an existing permission.
	for _, tc := range []struct {
		game, id, command, binding string
	}{
		{"factorio", "kick-player", "/kick {{.Params.player}} {{.Params.reason}}",
			`{"action":"actions.run","check":"reviewed-command-and-effects","dataRoot":"/data","game":"factorio","image":"image","implementation":{"command":"/kick {{.Params.player}} {{.Params.reason}}","id":"kick-player"},"rcon":{"protocol":"source"},"requires":["server.view"],"selector":{"actionId":"kick-player"},"viewField":""}`},
		{"vintage-story", "server-stats", "stats",
			`{"action":"actions.run","check":"reviewed-command-and-effects","dataRoot":"/data","game":"vintage-story","image":"image","implementation":{"command":"stats","id":"server-stats"},"rcon":{"protocol":"source"},"requires":["server.view","players.count"],"selector":{"actionId":"server-stats"},"viewField":""}`},
	} {
		spec := map[string]any{"game": tc.game, "rcon": map[string]any{"protocol": "source"}}
		cmd := map[string]any{"id": tc.id, "command": tc.command}
		want := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(tc.binding)))
		if got := commandCandidate(t, spec, cmd).Definition; got != want {
			t.Fatalf("%s: unchanged command now needs reapproval: got %s want %s", tc.id, got, want)
		}
	}
}

func TestCommandReviewBindsTargetTransportAndEffect(t *testing.T) {
	cmd := map[string]any{"id": "discipline", "command": "/kick {{.Params.player}} {{.Params.reason}}"}
	spec := map[string]any{"game": "factorio", "rcon": map[string]any{"protocol": "source"}, "consoleMode": "pty"}
	base := commandCandidate(t, spec, cmd)
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"id", "different"},
		{"command", "/ban {{.Params.player}} {{.Params.reason}}"},
		{"params", []any{map[string]any{"name": "reason", "default": "changed"}}},
		{"transport", "stdin"},
		{"commands", []any{"mp_pause_match", "mp_unpause_match"}},
	} {
		changed := maps.Clone(cmd)
		changed[tc.key] = tc.value
		if commandCandidate(t, spec, changed).Definition == base.Definition {
			t.Fatalf("%s reused approval after a binding change", tc.key)
		}
	}
	stdin := maps.Clone(spec)
	stdin["rcon"] = map[string]any{"protocol": "none"}
	p := commandCandidate(t, stdin, cmd)
	if p.Meaning["transport"] != "stdin" || p.Definition == base.Definition {
		t.Fatal("implicit transport changed without a new review")
	}
	// A future classifier change on identical template bytes must also
	// contribute to the digest, even if the selected command text is unchanged.
	for _, changed := range []CommandMapping{
		{Supported: true, Transport: "rcon", Effect: "players.ban"},
		{Supported: true, Transport: "rcon"},
		{Supported: true, Transport: "stdin", Effect: "players.kick"},
	} {
		meaning := map[string]any{}
		changed.bindCommand(meaning, spec, cmd, []string{"server.view"})
		raw, err := json.Marshal(meaning)
		if err != nil || string(raw) == "{}" || meaning["commandMapping"] != changed {
			t.Fatalf("changed authority absent from definition: %s %v", raw, err)
		}
	}
}

func TestCommandClassifierKeepsUnknownAndAmbiguousTransportsUnavailable(t *testing.T) {
	spec := map[string]any{"rcon": map[string]any{"protocol": "source"}}
	for _, cmd := range []map[string]any{
		{"id": "pause", "command": "mp_pause_match", "commands": []any{"stop"}},
		{"id": "pause", "command": "mp_pause_match", "transport": "stdin"},
		{"id": "pause", "command": "mp_pause_match", "transport": "other"},
		{"id": "pause", "command": "mp_pause_match", "transport": true},
		{"id": "pause", "command": "unknown"},
		{"id": "kick", "command": "/kick {{.Params.player}}"},
		{"id": "list-players", "command": "listplayers"},
		{"id": "server-stats", "command": "stats"},
	} {
		if got := ClassifyNamedCommand(spec, cmd); got.Supported || got.Effect != "" {
			t.Fatalf("unclassified command accepted: %+v", got)
		}
		p := commandCandidate(t, spec, cmd)
		if p.Meaning["classified"] != false {
			t.Fatalf("unavailable command shown as classified: %+v", p.Meaning)
		}
	}
}
