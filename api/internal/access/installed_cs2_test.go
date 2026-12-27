package access

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestInstalledCS2MatchReferee(t *testing.T) {
	srv := installedGameServer(t, filepath.Join("..", "..", "..", "modules", "cs2", "template.yaml"), "cs2")
	c := srv.Candidate
	p, err := emptyPublication(c.Identity).Propose(c, PublicationChange{Operation: "approve"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	matchControls := []string{"pause", "resume"}
	if len(p.Permissions) != 3 || len(p.Declared) != 1 || len(p.Recommendations) != 0 ||
		!slices.Equal(slices.Sorted(slices.Values(p.Declared["administrator"])), matchControls) {
		t.Fatalf("unexpected CS2 approval: %+v", p)
	}
	activated, err := p.Propose(c, PublicationChange{Operation: "activate-recommendation", Base: "power-user"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Recommendations) != 0 || len(activated.Recommendations) != 1 ||
		!slices.Equal(slices.Sorted(slices.Values(activated.Recommendations["power-user"])), matchControls) {
		t.Fatalf("unexpected CS2 recommendation: %+v", activated.Recommendations)
	}
	roleID := sa.TemplateRoleID(c.Identity, "match-referee")
	role := p.Roles[roleID]
	if !srv.Target.TemplateRoles[roleID] || role.ID != "match-referee" || role.DisplayName != "Match referee" ||
		!slices.Equal(slices.Sorted(slices.Values(role.Permissions)), []string{"match-status", "pause", "resume"}) {
		t.Fatalf("unexpected published referee role %q: %+v", roleID, role)
	}
	commands := srv.CommandIDs()
	for _, id := range []string{"pause-match", "unpause-match", "restart-round"} {
		if !slices.Contains(commands, id) {
			t.Fatalf("missing CS2 control %q", id)
		}
	}
	permissions := map[string]string{"pause-match": "pause", "unpause-match": "resume"}
	for _, extra := range c.QuickActions {
		if permissions[extra.Selector.ActionID] != "" {
			t.Fatalf("declared control also offered as %q", extra.ID)
		}
	}

	f := inventoryPolicy(t)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	check := func(phase string, assigned bool) {
		t.Helper()
		s, err := Load(ctx, f.replica, alex, srv.Target)
		if err != nil {
			t.Fatal(err)
		}
		gates := srv.Gates(ctx)
		expect := func(req Request, permission string) {
			t.Helper()
			d := s.Decide(req, gates)
			if !assigned || permission == "" {
				if d.Status == Permitted || d.ConsoleShortcut {
					t.Fatalf("%s: unexpected access to %+v", phase, d)
				}
				return
			}
			if d.Status != Permitted || d.ConsoleShortcut || len(d.Grants) != 1 ||
				d.Grants[0].Role != roleID || d.Grants[0].Permission != permission ||
				d.Grants[0].Template != c.Identity || d.Grants[0].Definition != srv.Target.Definitions[permission] {
				t.Fatalf("%s: expected only the referee's %q grant, got %+v", phase, permission, d)
			}
		}
		expect(srv.Request("server.view", sa.Selector{}, Projection("server.view")), "match-status")
		expect(srv.consoleRequest(), "")
		for _, id := range commands {
			expect(srv.Request("actions.run", sa.Selector{ActionID: id}, Projection("actions.run")), permissions[id])
		}
	}
	f.saveMapping(p, srv.Target)
	check("approved without assignment", false)
	f.direct(srv.Target, roleID)
	check("directly assigned", true)
	withdrawn, err := p.Propose(c, PublicationChange{Operation: "withdraw"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	f.saveMapping(withdrawn, srv.Target)
	check("withdrawn", false)
}
