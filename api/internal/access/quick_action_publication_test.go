package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func quickCandidate(t *testing.T, server Server) sa.Candidate {
	t.Helper()
	c := server.Candidate.WithInstalledQuickActions(server.templateSpec, server.image, server.dataRoot)
	if len(c.QuickActions) != 1 || c.QuickActions[0].ID != "quick:pause" {
		t.Fatalf("expected a single pause proposal: %+v", c)
	}
	return c
}

func TestQuickActionPublicationRequiresIndividualReview(t *testing.T) {
	srv, _, _ := installedCommandFixture()
	c := quickCandidate(t, srv)
	choice := c.QuickActions[0]
	p, err := emptyPublication(c.Identity).Propose(c, PublicationChange{Operation: "approve"}, 1)
	if err != nil || len(p.Permissions) != 0 {
		t.Fatalf("bulk approval included optional controls: %+v, %v", p, err)
	}
	change := PublicationChange{Operation: "publish-permission", ID: choice.ID}
	renew := PublicationChange{Operation: "reapprove", ID: choice.ID}
	if _, err := p.Propose(c, renew, 2); err == nil {
		t.Fatal("reapproved an unpublished quick action")
	}
	for _, alter := range []func(*sa.Candidate){
		func(c *sa.Candidate) { c.Identity = "other" },
		func(c *sa.Candidate) { c.QuickActions = nil },
		func(c *sa.Candidate) { c.QuickActions = append(c.QuickActions, choice) },
		func(c *sa.Candidate) { c.QuickActions[0].Selector.ActionID = "other" },
		func(c *sa.Candidate) { c.QuickActions[0].Meaning = nil },
		func(c *sa.Candidate) { c.QuickActions[0].Action = "console.send" },
		func(c *sa.Candidate) { c.Permissions = c.QuickActions },
	} {
		invalid := quickCandidate(t, srv)
		alter(&invalid)
		if _, err := p.Propose(invalid, change, 2); err == nil {
			t.Errorf("accepted invalid proposal: %+v", invalid)
		}
	}
	p, err = p.Propose(c, change, 2)
	if err != nil || len(p.Permissions) != 1 || p.Permissions[choice.ID].Definition != choice.Definition {
		t.Fatalf("single publication: %+v, %v", p, err)
	}
	if _, err := p.Propose(c, change, 3); err == nil {
		t.Fatal("published an existing quick action without explicit reapproval")
	}
	for _, epoch := range []int64{1, 2} {
		if _, err := p.Propose(c, renew, epoch); err == nil {
			t.Errorf("accepted stale reapproval epoch %d", epoch)
		}
	}
	if next, err := p.Propose(c, renew, 3); err != nil || next.Permissions[choice.ID].Epoch != 3 {
		t.Fatalf("same-definition reapproval after a rollback: %+v, %v", next, err)
	}
	for _, operation := range []string{"approve", "reject"} {
		next, err := p.Propose(c, PublicationChange{Operation: operation}, 3)
		if err != nil || next.Permissions[choice.ID].Epoch != 2 {
			t.Errorf("%s changed an independent approval: %+v, %v", operation, next, err)
		}
	}
	role := sa.DeclaredRole{ID: "match", Permissions: []string{choice.ID}}
	c.Roles = []sa.DeclaredRole{role}
	c.BaseRoleRecommendations = []sa.BaseContribution{{BaseRole: "viewer", Permissions: role.Permissions}}
	for _, invalid := range []PublicationChange{{Operation: "approve"}, {Operation: "publish-role", ID: role.ID}, {Operation: "activate-recommendation", Base: "viewer"}} {
		if _, err := p.Propose(c, invalid, 3); err == nil {
			t.Errorf("allowed a template to add a generated choice via %s", invalid.Operation)
		}
	}
	srv.commandEntry("pause")["command"] = "mp_unpause_match"
	changed := quickCandidate(t, srv)
	if _, err := p.Propose(changed, change, 4); err == nil {
		t.Fatal("published a changed command over a prior approval")
	}
	reviewed, err := p.Propose(changed, renew, 4)
	if err != nil || reviewed.Permissions[choice.ID].Definition == choice.Definition || reviewed.Permissions[choice.ID].Epoch != 4 {
		t.Fatalf("reapproval did not pin the new command: %+v, %v", reviewed, err)
	}
	withdrawn, err := reviewed.Propose(changed, PublicationChange{Operation: "withdraw"}, 5)
	if err != nil || len(withdrawn.Permissions) != 0 || len(withdrawn.predecessors) != 0 || len(withdrawn.requirements) != 0 {
		t.Fatalf("withdrawal retained a command: %+v, %v", withdrawn, err)
	}
}

func TestOptionalActionNeedsQualifiedAssignment(t *testing.T) {
	srv, actor, req := installedCommandFixture()
	ctx := auth.WithUser(t.Context(), &auth.User{ID: actor.UserID})
	c := quickCandidate(t, srv)
	d := c.QuickActions[0]
	ref := sa.PermissionReference{Template: c.Identity, ID: d.ID, Definition: d.Definition}
	sel := d.Selector
	sel.Template, sel.Definition = c.Identity, d.Definition
	g := sa.Grant{Action: d.Action, Selectors: []sa.Selector{sel}, TemplatePermission: &ref}
	published := map[string]approved{d.ID: {grant: g, definition: d.Definition}}
	srv.Target.Definitions = map[string]string{d.ID: d.Definition}
	srv.Target.effectivePermissions = c.AllPermissions()
	actor.Target = srv.Target
	actor.PrimaryAdmin = false
	actor.fleet = []fleetGrant{{key: "servers:read"}, {key: "servers:write"}}
	check := func(label string, s Snapshot, want bool) {
		t.Helper()
		result := s.Decide(req, srv.Gates(ctx))
		if (result.Status == Permitted) != want || result.ConsoleShortcut {
			t.Fatalf("%s: %+v", label, result)
		}
	}
	actor.applyTemplate(published, nil)
	check("publication without selection", actor, false)
	actor.allows = []assignment{{grants: []sa.Grant{{Action: d.Action, Selectors: []sa.Selector{req.Selector}}}}}
	check("unqualified dispatch selector", actor, false)
	actor.fleet = nil
	actor.allows = []assignment{{grants: []sa.Grant{{Action: d.Action, TemplatePermission: &ref}}}}
	actor.applyTemplate(published, nil)
	check("missing server view", actor, false)
	actor.allows = append(actor.allows, assignment{grants: []sa.Grant{{Action: "server.view"}}})
	check("published and assigned", actor, true)
	if !actor.CanTransfer([]sa.Grant{g}) {
		t.Fatal("holder of the exact selection could not transfer it within the ceiling")
	}
	for _, denied := range []block{{action: "server.view"}, {action: d.Action, selectors: g.Selectors}} {
		held := actor
		held.blocks = []block{denied}
		check("explicit Block", held, false)
	}
	stale := actor
	stale.Target.Unverified = map[string]bool{d.ID: true}
	check("unverified history", stale, false)
	actor.applyTemplate(nil, nil)
	check("withdrawn approval", actor, false)
}
