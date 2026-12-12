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
