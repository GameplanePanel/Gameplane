package serveraccess

import (
	"slices"
	"strings"
	"testing"
)

func requireConsoleEffects(t *testing.T, spec, action map[string]any, effects string) {
	t.Helper()
	got, ok := ConsoleEffects(spec, action)
	want := strings.Fields(effects)
	slices.Sort(got)
	slices.Sort(want)
	if !ok || !slices.Equal(got, want) {
		t.Fatalf("console effects = %v, valid = %v, want %v", got, ok, want)
	}
}

func TestConsoleEffectsDoNotAuthorizeDelegation(t *testing.T) {
	spec := moduleTestSpec("unturned")
	for _, tc := range []struct {
		line, params, effects string
	}{
		{`AdjustArena --zone={{.Params.zone}} --label="{{.Params.label}}"`, "zone label", ""},
		{"Kick {{.Params.player}}/{{.Params.reason}}", "player reason", "players.kick"},
		{"#AdminBan 42", "", "players.ban"},
		{"!server.Pardon 42", "", "players.unban"},
		{"/minecraft:KiCk 42", "", "players.kick"},
		{"ListPlayers", "", "players.roster players.identityDetails"},
		{"get-player-list", "", "players.roster players.identityDetails"},
		{"!server.ListAdmins", "", "players.operators players.identityDetails"},
		{"/listbans", "", "players.bans players.banDetails players.identityDetails"},
		{"whitelist list", "", "allowlist.view players.identityDetails"},
		{"/minecraft:whitelist ADD {{.Params.player}}", "player", "allowlist.add"},
		{"allowlist remove 42", "", "allowlist.remove"},
		{"#sv_shutdown", "", "power.stop power.restart"},
		{"server.DoExit", "", "power.stop"},
		{"!announceRestart 10", "", "power.restart"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			action := moduleTestAction(tc.line, tc.params)
			requireConsoleEffects(t, spec, action, tc.effects)
			if ClassifyNamedCommand(spec, action).Supported {
				t.Fatal("native console action was also accepted for delegation")
			}
		})
	}
}

func TestConsoleEffectsKeepExactMappings(t *testing.T) {
	spec := moduleTestSpec("example")
	// The reviewed shutdown definition has one specific effect even though
	// the raw shutdown verb can mean either stopping or restarting.
	requireConsoleEffects(t, spec, moduleTestAction("shutdown {{.Params.seconds}} {{.Params.message}}", "seconds message"), "power.restart")
	requireConsoleEffects(t, spec, moduleTestAction("exec {{.Params.cfg}}", "cfg"), "console.send")
	requireConsoleEffects(t, spec, moduleTestAction("save-all flush", ""), "")
}

func TestConsoleEffectsCheckEveryStatement(t *testing.T) {
	spec := map[string]any{"game": "example", "consoleMode": "pty"}
	for _, tc := range []struct {
		lines   []any
		effects string
	}{
		{[]any{"save-all flush", "cancelshutdown", "stop"}, "power.restart power.stop"},
		{[]any{"Kick 42/reason", "server.AdminBan 12", "/list"}, "players.kick players.ban players.roster players.identityDetails"},
		{[]any{"save; !server.quit", "/whitelist add player\n#unban 7"}, "power.stop allowlist.add players.unban"},
	} {
		action := map[string]any{"id": "sequence", "transport": "stdin", "commands": tc.lines}
		requireConsoleEffects(t, spec, action, tc.effects)
		if ClassifyNamedCommand(spec, action).Supported {
			t.Errorf("native sequence %v was also accepted for delegation", tc.lines)
		}
	}
}

func TestConsoleEffectsRejectMalformedActions(t *testing.T) {
	spec := moduleTestSpec("example")
	for name, action := range map[string]map[string]any{
		"missing ID":          {"command": "save"},
		"missing command":     {"id": "control"},
		"mixed declarations":  {"id": "control", "command": "save", "commands": []any{"stop"}},
		"empty sequence":      {"id": "control", "commands": []any{}},
		"empty line":          {"id": "control", "commands": []any{"stop", " \t"}},
		"non-string line":     {"id": "control", "commands": []any{"list", 42}},
		"NUL":                 moduleTestAction("save\x00stop", ""),
		"duplicate parameter": moduleTestAction("save {{.Params.slot}}", "slot slot"),
		"bad flag":            {"id": "control", "command": "save", "danger": "true"},
		"unknown transport":   {"id": "control", "command": "save", "transport": "http"},
		"unavailable PTY":     {"id": "control", "command": "save", "transport": "stdin"},
	} {
		if effects, ok := ConsoleEffects(spec, action); ok || len(effects) != 0 {
			t.Errorf("%s: console effects = %v, valid = %v", name, effects, ok)
		}
	}
}
