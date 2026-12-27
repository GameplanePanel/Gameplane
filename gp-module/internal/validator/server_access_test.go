package validator

import (
	"strings"
	"testing"
)

const accessFixture = `  capabilities:
    actions:
      - id: pause-match
        displayName: Pause
        transport: rcon
        command: mp_pause_match
  serverAccess:
    permissions:
      - {id: status, action: server.view}
      - {id: pause, action: actions.run, selector: {actionId: pause-match}}
    baseRoleAdditions:
      - {baseRole: administrator, permissions: [pause]}
    baseRoleRecommendations:
      - {baseRole: power-user, permissions: [pause]}
    roles:
      - {id: referee, displayName: Referee, permissions: [status, pause]}
`

func TestTemplateServerAccess(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement, want string }{
		{"valid", "", "", ""},
		{"missing local permission", "[status, pause]", "[absent]", "absent"},
		{"foreign permission", "[status, pause]", "[cs2/pause]", "cs2/pause"},
		{"duplicate id", "id: pause, action:", "id: status, action:", "duplicate"},
		{"duplicate reference", "[status, pause]", "[pause, pause]", "duplicate"},
		{"unknown action", "server.view", "panel.admin", "panel.admin"},
		{"protected action", "server.view", "members.invite", "members.invite"},
		{"extra selector", "actionId: pause-match", "actionId: pause-match, field: image", "selector"},
		{"unknown command", "actionId: pause-match", "actionId: absent", "absent"},
		{"boolean flags", "displayName: Pause", "displayName: Pause\n        danger: true\n        confirm: false", ""},
		{"nested danger", "displayName: Pause", "displayName: Pause\n        danger: {text: private}", "danger must be a boolean"},
		{"quoted confirmation", "displayName: Pause", "displayName: Pause\n        confirm: 'false'", "confirm must be a boolean"},
		{"disguised moderation", "mp_pause_match", "kick {{.Params.player}}", "players.kick"},
		{"viewer write", "baseRole: power-user", "baseRole: viewer", "viewer"},
		{"unknown base", "baseRole: administrator", "baseRole: admin", "admin"},
		{"empty role", "[status, pause]", "[]", "empty"},
		{"unknown field", "actionId: pause-match", "unrestricted: true", "unrestricted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fragment := accessFixture
			if tc.old != "" {
				fragment = strings.Replace(fragment, tc.old, tc.replacement, 1)
			}
			report, err := ValidateFiles("srv-test", srvFilesFor("", fragment), ValidateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var problems []string
			for _, f := range report.Findings {
				if strings.HasPrefix(f.Field, "spec.serverAccess") {
					problems = append(problems, f.Message)
				}
			}
			if (len(problems) == 0) != (tc.want == "") || !strings.Contains(strings.Join(problems, "\n"), tc.want) {
				t.Errorf("expected %q, got %v", tc.want, problems)
			}
		})
	}
}

func TestTemplatePermissionsMatchEffectiveTargets(t *testing.T) {
	for _, tc := range []struct{ name, action, field, fragment, want string }{
		{"environment default", "settings.environment.edit", "port", "configSchema: [{name: port}]", ""},
		{"environment explicit", "settings.environment.view", "port", "configSchema: [{name: port, target: env, envName: PORT}]", ""},
		{"file as environment", "settings.environment.edit", "port", "configSchema: [{name: port, target: file}]", "environment"},
		{"missing environment", "settings.environment.view", "port", "configSchema: [{name: host}]", "port"},
		{"ambiguous environment", "settings.environment.edit", "port", "configSchema: [{name: port}, {name: port}]", "ambiguous"},
		{"file as game setting", "settings.game.view", "port", "configSchema: [{name: port, target: file}]", ""},
		{"missing metric", "metrics.view", "fps", "capabilities: {}", "fps"},
		{"duplicate metric", "metrics.view", "fps", "capabilities: {status: {metrics: [{id: fps, command: fps}, {id: fps, command: tick}]}}", "ambiguous"},
		{"unrelated metric", "metrics.view", "fps", "capabilities: {status: {metrics: [{id: fps, command: fps}, {id: tick, command: ticks}]}}", ""},
		{"moderation as metric", "metrics.view", "fps", "capabilities: {status: {metrics: [{id: fps, command: 'kick bot'}]}}", "players.kick"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			accessSpecCase(t, tc.fragment, "action: "+tc.action+", selector: {field: "+tc.field+"}", "", tc.want)
		})
	}
}

func TestCanonicalCommandsCannotHideInAliasesOrMetrics(t *testing.T) {
	const kick = "/kick {{.Params.player}} {{.Params.reason}}"
	const ban = "/ban {{.Params.player}} {{.Params.reason}}"
	const unban = "/unban {{.Params.player}}"
	for _, tc := range []struct {
		label   string
		command any
		metric  bool
		want    string
	}{
		{"supported slash kick", kick, false, ""},
		{"supported slash ban", ban, false, ""},
		{"supported slash unban", unban, false, ""},
		{"slash kick as a metric", kick, true, "players.kick"},
		{"slash ban as a metric", ban, true, "players.ban"},
		{"slash unban as a metric", unban, true, "players.unban"},
		{"single-item sequence", []any{kick}, false, "players.kick"},
		{"later operation", []any{"status", ban}, false, "players.ban"},
		{"similar kick", "/kick {{.Params.player}}", false, "players.kick"},
		{"different case", "/BAN {{.Params.player}} {{.Params.reason}}", false, "players.ban"},
		{"prefixed moderation", "#kick {{.Params.number}}", false, "players.kick"},
		{"admin alias", "AdminKick {{.Params.user}}", false, "players.kick"},
		{"alternate ban", "banuser {{.Params.player}}", false, "players.ban"},
		{"alternate unban", "UnbanPlayer {{.Params.player}}", true, "players.unban"},
		{"indirect metric", "status; /pardon player", true, "players.unban"},
		{"shutdown alias", "status\n/SV_SHUTDOWN", true, "power.stop"},
		{"stop alias", "/quit", false, "power.stop"},
		{"restart alias", "restart {{.Params.seconds}}", false, "power.restart"},
		{"metric cannot pause", "mp_pause_match", true, "single named action"},
		{"metric cannot save", "save-all flush", true, "single named action"},
		{"difficulty setter", "difficulty hard", true, "game action"},
		{"mixed write", "difficulty; SaveWorld", true, "game action"},
		{"protected roster", "listplayers", true, "player projection"},
		{"bare difficulty", "difficulty", true, ""},
		{"unrelated metric", "status", true, ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			entry := map[string]any{"id": "probe"}
			if _, sequence := tc.command.([]any); sequence {
				entry["commands"] = tc.command
			} else {
				entry["command"] = tc.command
			}
			action, selector := "actions.run", "actionId"
			caps := map[string]any{"actions": []any{entry}}
			if tc.metric {
				action, selector = "metrics.view", "field"
				caps = map[string]any{"status": map[string]any{"metrics": []any{entry}}}
			}
			spec := map[string]any{
				"rcon":         map[string]any{"protocol": "source"},
				"capabilities": caps,
				"serverAccess": map[string]any{"permissions": []any{
					map[string]any{"id": "control", "action": action, "selector": map[string]any{selector: "probe"}},
				}},
			}
			findings, err := ValidateAccessSpec(spec)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(findings) != 0 {
					t.Fatalf("unexpected findings: %+v", findings)
				}
			} else if len(findings) != 1 || findings[0].Field != "spec.serverAccess.permissions[0]" || !strings.Contains(findings[0].Message, tc.want) {
				t.Fatalf("expected %s at permission 0, got %+v", tc.want, findings)
			}
		})
	}
}

func TestStatusAuthoringChecksUnselectedQueriesAndExactCountExtraction(t *testing.T) {
	// A dashboard permission is optional, but monitoring can still poll
	// every readout. Authoring must check even a template with no grants.
	fragment := `  rcon: {protocol: source, port: 25575}
  capabilities:
    status:
      metrics:
        - {id: query, displayName: Difficulty, command: difficulty, regex: '(?P<value>.*)'}
        - {id: count, displayName: Count, command: list, regex: 'There are (?P<value>\d+) of a max'}
        - {id: write, displayName: Write, command: 'seed; difficulty hard', regex: '(?P<value>.*)'}
        - {id: roster, displayName: Roster, command: list, regex: '(?P<value>.*)'}
`
	report, err := ValidateFiles("srv-test", srvFilesFor("", fragment), ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var fields []string
	for _, finding := range report.Findings {
		if strings.HasPrefix(finding.Field, "spec.capabilities.status.metrics[") && strings.HasSuffix(finding.Field, "].command") && finding.Level == SeverityError {
			fields = append(fields, finding.Field)
		}
	}
	if strings.Join(fields, ",") != "spec.capabilities.status.metrics[2].command,spec.capabilities.status.metrics[3].command" {
		t.Fatalf("unexpected read-only checks: %v (%v)", fields, report.Findings)
	}
}

func TestMetricPermissionValidationUsesTheEffectiveAdapter(t *testing.T) {
	for _, tc := range []struct {
		game, protocol, command, regex string
		valid                          bool
	}{
		{"minecraft-java", "source", "list", `There are (?P<value>\d+) of a max`, true},
		{"minecraft-java", "source", "list", "(?P<value>.*)", false},
		{"minecraft-java", "rest", "list", `There are (?P<value>\d+) of a max`, false},
		{"vintage-story", "source", "stats", "(?P<value>.*)", false},
		{"other", "rest", "stats", "(?P<value>.*)", true},
		{"other", "palworld", "settings", "(?P<value>.*)", false},
		{"palworld", "palworld", "announce hello", "(?P<value>.*)", false},
	} {
		spec := map[string]any{
			"game": tc.game, "rcon": map[string]any{"protocol": tc.protocol},
			"capabilities": map[string]any{"status": map[string]any{"metrics": []any{map[string]any{"id": "read", "command": tc.command, "regex": tc.regex}}}},
			"serverAccess": map[string]any{"permissions": []any{map[string]any{"id": "view", "action": "metrics.view", "selector": map[string]any{"field": "read"}}}},
		}
		findings, err := ValidateAccessSpec(spec)
		if err != nil || (len(findings) == 0) != tc.valid || !tc.valid && (len(findings) != 1 || findings[0].Field != "spec.serverAccess.permissions[0]") {
			t.Errorf("metric %s/%s %q: findings=%+v, err=%v", tc.game, tc.protocol, tc.command, findings, err)
		}
	}
}

func TestOperatorTemplateContributionsExcludeSensitiveTargets(t *testing.T) {
	for _, tc := range []struct{ label, fragment, permission, want string }{
		{"routine", "configSchema: [{name: title}]", "action: settings.game.edit, selector: {field: title}", ""},
		{"secret", "configSchema: [{name: pwd, type: password}]", "action: settings.game.edit, selector: {field: pwd}", "password"},
		{"protected secret view", "configSchema: [{name: pwd, type: password}]", "action: settings.game.view, selector: {field: pwd}", "password"},
		{"credential alias", "configSchema: [{name: passwordAlias, envName: KEY}]\n  capabilities: {mods: {registry: {providers: [{provider: curseforge, modpacks: {apiKeyEnv: KEY}}]}}}", "action: settings.game.edit, selector: {field: passwordAlias}", "content control"},
		{"file alias", "configSchema: [{name: plain, target: file, envName: KEY}]\n  capabilities: {mods: {registry: {providers: [{provider: curseforge, modpacks: {apiKeyEnv: KEY}}]}}}", "action: settings.game.edit, selector: {field: plain}", ""},
		{"root", "configSchema: []", "action: files.list, selector: {path: ., mode: subtree}", "root"},
		{"managed root", "configFiles: [{path: cfg/main}]", "action: files.read, selector: {path: ., mode: subtree}", "managed config"},
		{"managed child", "configFiles: [{path: './cfg//main'}]", "action: files.write, selector: {path: cfg, mode: subtree}", "managed config"},
		{"shared loader", "capabilities: {mods: {path: plugins}}", "action: files.mkdir, selector: {path: plugins/new, mode: exact}", "loader"},
		{"version loader", "capabilities: {mods: {loaders: {test: {path: game/plugins}}}}", "action: files.write, selector: {path: game, mode: subtree}", "loader"},
		{"loader sibling", "capabilities: {mods: {path: mods}}", "action: files.read, selector: {path: mods-info, mode: exact}", ""},
		{"game root sibling", "configFiles: [{path: cfg-private/token}]", "action: files.write, selector: {path: cfg, mode: subtree}", ""},
	} {
		t.Run(tc.label, func(t *testing.T) {
			for _, source := range []string{"baseRoleAdditions", "baseRoleRecommendations"} {
				accessSpecCase(t, tc.fragment, tc.permission, source+": [{baseRole: operator, permissions: [readout]}]", tc.want)
			}
		})
	}
}

func accessSpecCase(t *testing.T, fragment, permission, contribution, want string) {
	t.Helper()
	source := "  " + fragment + "\n  serverAccess:\n    permissions: [{id: readout, " + permission + "}]\n    " + contribution + "\n"
	report, err := ValidateFiles("srv-test", srvFilesFor("", source), ValidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range report.Findings {
		if strings.HasPrefix(f.Field, "spec.serverAccess") {
			got = append(got, f.Message)
		}
	}
	if (len(got) == 0) != (want == "") || !strings.Contains(strings.Join(got, "\n"), want) {
		t.Fatalf("wanted %q for %q, got %v", want, source, got)
	}
}
