package serveraccess

import (
	"slices"
	"strings"
	"testing"
)

func moduleTestSpec(game string) map[string]any {
	return map[string]any{"game": game, "rcon": map[string]any{"protocol": "source"}}
}

func moduleTestAction(line, names string) map[string]any {
	action := map[string]any{"id": "control", "command": line}
	var params []any
	for _, name := range strings.Fields(names) {
		params = append(params, map[string]any{"name": name, "type": "string"})
	}
	if len(params) != 0 {
		action["params"] = params
	}
	return action
}

func TestModuleCommandForms(t *testing.T) {
	for _, tc := range []struct {
		line, names, effect string
	}{
		{"SaveWorld", "", ""},
		{"weather {{.Params.weather}}", "weather", ""},
		{"AdminChangeLayer {{.Params.map}}", "map", ""},
		{"#lock", "", ""},
		{"/save", "", ""},
		{"server.SaveGame {{.Params.name}}", "name", ""},
		{"mp_restartgame", "", ""},
		{"bot_kick", "", ""},
		{"say -1 {{.Params.message}}", "message", ""},
		{`ServerChat "{{.Params.message}}"`, "message", ""},
		{"set-next-mission {{.Params.group}} {{.Params.name}} {{.Params.maxTime}}.0", "group name maxTime", ""},
		{"set-time-remaining {{.Params.seconds}}.0", "seconds", ""},
		{"stoprain", "", ""},
		{"gamerule doDaylightCycle {{.Params.value}}", "value", ""},
		{"stop", "", "power.stop"},
		{"restart", "", "power.restart"},
		{`restart {{.Params.seconds}} "{{.Params.message}}"`, "seconds message", "power.restart"},
		{"announcerestart {{.Params.minutes}}", "minutes", "power.restart"},
		{"cancelshutdown", "", "power.restart"},
		{"exec {{.Params.cfg}}", "cfg", "console.send"},
		{"op {{.Params.player}}", "player", "console.send"},
		{"deop {{.Params.player}}", "player", "console.send"},
		{"/mute {{.Params.player}}", "player", "console.send"},
	} {
		got := ClassifyNamedCommand(moduleTestSpec("example"), moduleTestAction(tc.line, tc.names))
		if !got.Supported || got.Transport != "rcon" || got.Effect != tc.effect {
			t.Errorf("%q mapped to %+v, want effect %q", tc.line, got, tc.effect)
		}
	}
}

func TestModuleCommandRejectsIndirectAndProtectedForms(t *testing.T) {
	for _, line := range []string{
		"", " ", " save", "save;", "save | stop", "save&&stop", "save\rstop", "save\nstop", "save\tstop", "save\x00",
		"{{.Params.name}}", "foo{{.Params.name}}", "save {{.Params.missing}}", "save {{ .Params.name }}",
		"save {{printf .Params.name}}", "save {{.Params.name | html}}", "save {{.Params.name}}foo", `save "{{.Params.name}}`,
		"save $(stop)", "save \u2028stop", "sávé", "//stop", "admin::kick", "kickid 42", "AdminKick player",
		"/minecraft:KiCk player", "!ban-ip 1.2.3.4", "#AdminBan player", "server.Pardon player", "unbanuser player",
		"list", "ListPlayers", "/listbans", "#players", "playerList", "get-player-list", "roster", "status", "stats",
		"server.allowlist add player", "minecraft:whitelist add player", "execute run stop", "alias x stop", "rcon stop",
		"eval stop", "script stop", "macro stop", "vstr stop", "exec file.cfg", "EXEC {{.Params.cfg}}", "/op player",
		"op {{.Params.name}}", "deop player", "/mute player", "server.mute player", "cancelshutdown 30",
		"minecraft:function foo:stop", "schedule function foo:ban 3s", "/c {{.Params.name}}", "/sc {{.Params.name}}",
		"/silent-command {{.Params.name}}", "/command {{.Params.name}}", "users", "banlist", "ShowPlayers", "kickall",
		"lua_run {{.Params.name}}", "exec_async startup.cfg",
	} {
		got := ClassifyNamedCommand(moduleTestSpec("example"), moduleTestAction(line, "name cfg"))
		if got.Supported {
			t.Errorf("unexpectedly supported %q as %+v", line, got)
		}
	}
}

func TestModuleCommandSequences(t *testing.T) {
	spec := moduleTestSpec("minecraft-java")
	action := moduleTestAction("", "message player reason")
	delete(action, "command")
	action["commands"] = []any{"say {{.Params.message}}", "save-all flush", "stop"}
	if got := ClassifyNamedCommand(spec, action); !got.Supported || got.Effect != "power.stop" {
		t.Fatalf("stop sequence mapped to %+v", got)
	}
	for _, sequence := range []any{
		nil, "save", []any{}, []any{"save", 42}, []any{"save", ""}, []any{"save", "listplayers"},
		[]any{"say {{.Params.message}}", "/ban {{.Params.player}} {{.Params.reason}}"},
		[]any{"stop", "restart"}, []any{"op {{.Params.player}}", "stop"},
		[]any{"save-all flush", "minecraft:function foo:stop"},
	} {
		action["commands"] = sequence
		if got := ClassifyNamedCommand(spec, action); got.Supported {
			t.Errorf("unexpectedly supported sequence %v as %+v", sequence, got)
		}
	}
}

func TestModuleCommandRequiresDefinitionAndTransport(t *testing.T) {
	spec := moduleTestSpec("example")
	for _, action := range []map[string]any{
		{"command": "save"},
		{"id": "save"},
		{"id": "save", "command": 1},
		{"id": "save", "command": "save", "commands": []any{"save"}},
		{"id": "save", "command": "save", "params": "name"},
		{"id": "save", "command": "save", "params": []any{nil}},
		{"id": "save", "command": "save", "transport": "http"},
		{"id": "save", "command": "save", "transport": 42},
		moduleTestAction("save {{.Params.name}}", "name name"),
	} {
		if got := ClassifyNamedCommand(spec, action); got.Supported {
			t.Errorf("unexpectedly supported action %v", action)
		}
	}
	action := moduleTestAction("save", "")
	if ClassifyNamedCommand(moduleTestSpec(""), action).Supported {
		t.Error("missing game was accepted")
	}
	spec["consoleMode"] = "pty"
	spec["rcon"] = map[string]any{"protocol": "none"}
	action["transport"] = "rcon"
	if ClassifyNamedCommand(spec, action).Supported {
		t.Error("unavailable RCON was accepted")
	}
	action["transport"] = "stdin"
	if got := ClassifyNamedCommand(spec, action); !got.Supported || got.Transport != "stdin" {
		t.Errorf("PTY action mapped to %+v", got)
	}
	spec["consoleMode"] = "none"
	if ClassifyNamedCommand(spec, action).Supported {
		t.Error("unavailable stdin was accepted")
	}
}

func TestModuleCommandTerrariaTime(t *testing.T) {
	spec := map[string]any{"game": "terraria", "consoleMode": "pty", "rcon": map[string]any{"protocol": "none"}}
	param := map[string]any{"name": "time", "type": "enum", "enum": []any{"dawn", "noon", "dusk", "midnight"}, "default": "noon", "required": true}
	action := map[string]any{"id": "set-time", "command": "{{.Params.time}}", "params": []any{param}, "transport": "stdin"}
	if got := ClassifyNamedCommand(spec, action); !got.Supported || got.Effect != "" {
		t.Fatalf("time enum mapped to %+v", got)
	}
	spec["game"] = "other"
	if ClassifyNamedCommand(spec, action).Supported {
		t.Error("another game accepted a dynamic verb")
	}
	spec["game"] = "terraria"
	param["default"] = "stop"
	if ClassifyNamedCommand(spec, action).Supported {
		t.Error("accepted a default outside the enum")
	}
	delete(param, "default")
	for _, values := range []any{nil, []any{}, []any{"noon", "kick"}, []any{123}} {
		param["enum"] = values
		if ClassifyNamedCommand(spec, action).Supported {
			t.Errorf("unsafe time enum %v was accepted", values)
		}
	}
}

func TestModuleCommandDontStarveTogether(t *testing.T) {
	spec := map[string]any{"game": "dont-starve-together", "consoleMode": "pty"}
	for _, tc := range []struct {
		line, name, kind string
		want             bool
	}{
		{"c_save()", "", "", true},
		{"c_regenerateworld()", "", "", true},
		{`c_announce("{{.Params.message}}")`, "message", "string", true},
		{`TheWorld:PushEvent("ms_setseason", "{{.Params.season}}")`, "season", "enum", true},
		{"c_rollback({{.Params.days}})", "days", "int", true},
		{"c_rollback({{.Params.days}})", "days", "string", false},
		{"c_rollback({{.Params.days}})", "", "", false},
		{"c_save();c_regenerateworld()", "", "", false},
		{"c_shutdown()", "", "", false},
	} {
		action := moduleTestAction(tc.line, "")
		if tc.name != "" {
			action["params"] = []any{map[string]any{"name": tc.name, "type": tc.kind}}
		}
		if got := ClassifyNamedCommand(spec, action); got.Supported != tc.want {
			t.Errorf("%q with %q mapped to %+v", tc.line, tc.kind, got)
		}
		if ClassifyNamedCommand(moduleTestSpec("other"), action).Supported {
			t.Errorf("another game accepted %q", tc.line)
		}
	}
}

func TestModuleCommandApprovalBinding(t *testing.T) {
	spec := moduleTestSpec("cs2")
	legacy := map[string]any{"id": "pause", "command": "mp_pause_match"}
	original := originalCommandMapping(spec, legacy)
	if !original.Supported || ClassifyNamedCommand(spec, legacy) != original {
		t.Fatal("legacy mapping changed")
	}
	meaning := map[string]any{}
	original.bindCommand(meaning, spec, legacy, []string{"server.view"})
	if _, present := meaning["commandMapping"]; present {
		t.Fatal("legacy approval unexpectedly gained a mapping")
	}
	action := moduleTestAction("exec {{.Params.cfg}}", "cfg")
	m := ClassifyNamedCommand(spec, action)
	if !m.Supported || m.Effect != "console.send" || originalCommandMapping(spec, action).Supported {
		t.Fatalf("expected a newly supported console action, got %+v", m)
	}
	meaning = map[string]any{}
	m.bindCommand(meaning, spec, action, []string{"server.view"})
	if meaning["commandMapping"] != m {
		t.Fatal("approval did not bind the new action semantics")
	}
	candidate := commandCandidate(t, spec, action)
	requires, _ := candidate.Meaning["requires"].([]string)
	if candidate.Meaning["classified"] != true || !slices.Contains(requires, "console.send") {
		t.Fatalf("candidate did not expose the additional console effect: %v", candidate.Meaning)
	}
}
