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
