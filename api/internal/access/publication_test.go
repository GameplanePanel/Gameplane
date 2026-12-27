package access

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestPublishDeclarationsAndIndependentSources(t *testing.T) {
	f := newPolicy(t)
	ctx := t.Context()
	const origin = "oci:registry/cs2#signer"
	first := target("eu")
	first.Template = origin
	alias := target("us")
	alias.Template = origin
	alias.Cluster = "us"
	alias.RegistrationUID = "us1"
	role := sa.TemplateRoleID(origin, "referee")
	first.TemplateRoles = map[string]bool{role: true}
	alias.TemplateRoles = first.TemplateRoles
	defs := map[string]string{"see": "v1", "pause": "pause-v1", "resume": "resume-v1"}
	first.Definitions, alias.Definitions = defs, defs
	c := sa.Candidate{Identity: origin, Permissions: []sa.PermissionDefinition{{ID: "see", Action: "server.view", Definition: "v1"}, {ID: "pause", Action: "actions.run", Selector: sa.Selector{ActionID: "pause"}, Definition: "pause-v1"}, {ID: "resume", Action: "actions.run", Selector: sa.Selector{ActionID: "resume"}, Definition: "resume-v1"}},
		BaseRoleAdditions: []sa.BaseContribution{{BaseRole: "administrator", Permissions: []string{"pause", "resume"}}}, BaseRoleRecommendations: []sa.BaseContribution{{BaseRole: "power-user", Permissions: []string{"pause", "resume"}}}, Roles: []sa.DeclaredRole{{ID: "referee", DisplayName: "Match referee", Permissions: []string{"see", "pause", "resume"}}}}
	p, err := ReadPublication(ctx, f.writer.DB, origin)
	if err != nil {
		t.Fatal(err)
	}
	var epoch int64 = 10
	propose := func(op, id, base string) Publication {
		t.Helper()
		epoch++
		next, err := p.Propose(c, PublicationChange{op, id, base}, epoch)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	save := func(next Publication) {
		t.Helper()
		tx, err := f.writer.BeginUserManagement(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := SavePublication(ctx, tx, next); err != nil {
			t.Fatal(err)
		}
		if err := SaveReviewedDepartures(ctx, tx, p, next, []Target{first, alias}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		p, err = ReadPublication(ctx, f.replica.DB, origin)
		if err != nil || !reflect.DeepEqual(p, next) {
			t.Fatalf("persisted publication differs: %v", err)
		}
	}
	request := func(id string) Request {
		return Request{Action: "actions.run", Operation: Projection("actions.run"), Selector: sa.Selector{ActionID: id, Template: origin, Definition: defs[id]}}
	}
	gates := Gates{Credential: func(Request) bool { return true }, Resolve: func(Request, sa.Action) ([]Request, bool) { return nil, true }}
	compare := func(target Target, next Publication, r Request, want string) {
		t.Helper()
		snap, err := PreviewPublication(ctx, f.replica.DB, alex, target, next)
		if err != nil {
			t.Fatal(err)
		}
		d := snap.Decide(r, gates)
		if d.Status != want {
			t.Fatalf("preview %+v want %v", d, want)
		}
		save(next)
		loaded, err := Load(ctx, f.replica, alex, target)
		if err != nil {
			t.Fatal(err)
		}
		actual := loaded.Decide(r, gates)
		if !reflect.DeepEqual(actual, d) {
			t.Fatalf("preview and dispatch disagree: %+v vs %+v", d, actual)
		}
	}
	save(propose("reject", "", ""))
	if len(p.Permissions) != 0 {
		t.Fatal("rejection published permissions")
	}
	if _, err := p.Propose(c, PublicationChange{Operation: "publish-role", ID: "referee"}, epoch); !errors.Is(err, db.ErrAccessChange) {
		t.Fatal("published role containing unpublished rights", err)
	}
	explicit := first
	explicit.Name, explicit.UID = "custom-moderation", "custom-uid"
	qualified := func(id string) sa.Grant {
		return sa.Grant{Action: "actions.run", TemplatePermission: &sa.PermissionReference{Template: origin, ID: id, Definition: defs[id]}}
	}
	f.direct(explicit, "", sa.Grant{Action: "server.view"}, qualified("pause"), qualified("resume"))
	for _, id := range []string{"see", "pause", "resume"} {
		save(propose("publish-permission", id, ""))
		if id == "pause" {
			d := f.snap(explicit).Decide(request("pause"), gates)
			if len(d.Grants) != 1 || d.Grants[0].Template != origin || d.Grants[0].Permission != id || d.Grants[0].Definition != defs[id] {
				t.Fatalf("missing explicit permission provenance: %+v", d.Grants)
			}
		}
		if id == "pause" && (f.snap(explicit).Decide(request("pause"), gates).Status != Permitted || f.snap(explicit).Decide(request("resume"), gates).Status == Permitted) {
			t.Fatal("publication failed to distinguish the two explicit custom selections")
		}
	}
	save(propose("publish-role", "referee", ""))
	if f.snap(first).Decide(request("pause"), gates).Status == Permitted {
		t.Fatal("publishing granted unassigned user access")
	}
	f.direct(first, "administrator")
	f.direct(alias, "power-user")
	inherited := first
	inherited.Name, inherited.UID, inherited.Namespace, inherited.NamespaceUID = "inherited", "inherit-uid", "division", "division-uid"
	f.binding(inherited, "inherited-admin", inherited.Namespace, inherited.NamespaceUID, "administrator")
	copyRole := first
	copyRole.Name, copyRole.UID = "same-display-name", "same-name-uid"
	f.exec("INSERT INTO server_access_roles(id,name,grants) SELECT 'local-admin-copy',name,grants FROM server_access_roles WHERE id='administrator'")
	f.direct(copyRole, "local-admin-copy")
	compare(first, propose("approve", "", ""), request("pause"), Permitted)
	for _, id := range []string{"pause", "resume"} {
		if f.snap(first).Decide(request(id), gates).Status != Permitted || f.snap(inherited).Decide(request(id), gates).Status != Permitted || f.snap(copyRole).Decide(request(id), gates).Status == Permitted {
			t.Fatalf("%s lost a base contribution or reached its same-named custom copy", id)
		}
	}
	mask, err := json.Marshal([]sa.Selector{request("pause").Selector})
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('pause-hold',?,?,?,?,?,?,?,'actions.run',?)`, alex, first.Cluster, first.RegistrationUID, first.Namespace, first.NamespaceUID, first.Name, first.UID, string(mask))
	if d := f.snap(first).Decide(request("pause"), gates); d.Status != Denied || len(d.Blocks) != 1 || f.snap(first).Decide(request("resume"), gates).Status != Permitted {
		t.Fatal("matching Block lost its selection", d)
	}
	f.exec("DELETE FROM access_blocks WHERE id='pause-hold'")
	if f.snap(alias).Decide(request("pause"), gates).Status == Permitted {
		t.Fatal("automatically activated recommendation")
	}
	compare(alias, propose("activate-recommendation", "", "power-user"), request("pause"), Permitted)
	compare(alias, propose("withdraw-recommendation", "", "power-user"), request("pause"), Denied)
	f.binding(alias, "tournament", alias.Namespace, alias.NamespaceUID, role)
	save(propose("activate-recommendation", "", "power-user"))
	// Withdrawing the declared addition removes just that base's source.
	compare(first, propose("withdraw-declared", "", "administrator"), request("pause"), Denied)
	if f.snap(inherited).Decide(request("pause"), gates).Status == Permitted ||
		f.snap(alias).Decide(request("pause"), gates).Status != Permitted ||
		f.snap(explicit).Decide(request("pause"), gates).Status != Permitted ||
		len(p.Recommendations["power-user"]) != 2 || len(p.Roles) != 1 {
		t.Fatal("withdrawal changed an independent recommendation, optional role or explicit permission")
	}
	if _, err := p.Propose(c, PublicationChange{Operation: "withdraw-declared", Base: "administrator"}, epoch); !errors.Is(err, db.ErrAccessChange) {
		t.Fatal("accepted withdrawal of an absent contribution", err)
	}
	compare(first, propose("approve", "", ""), request("pause"), Permitted)
	c.BaseRoleRecommendations = nil
	compare(alias, propose("withdraw-recommendation", "", "power-user"), request("pause"), Permitted)
	if f.snap(alias).Decide(request("resume"), gates).Status != Permitted {
		t.Fatal("named role did not supply its independent grant")
	}
	wrong := alias
	wrong.Template = "oci:fork/cs2#other"
	if f.snap(wrong).Decide(request("pause"), gates).Status == Permitted {
		t.Fatal("fork shared approval")
	}
	changed := alias
	changed.Definitions = map[string]string{"see": "v1", "pause": "pause-v2", "resume": "resume-v1"}
	changedExplicit := explicit
	changedExplicit.Definitions = changed.Definitions
	if f.snap(changedExplicit).Decide(request("pause"), gates).Status == Permitted || f.snap(changedExplicit).Decide(request("resume"), gates).Status != Permitted {
		t.Fatal("changed semantics reused an explicit selection or removed its independent sibling")
	}
	if f.snap(changed).Decide(request("pause"), gates).Status == Permitted || f.snap(changed).Decide(request("resume"), gates).Status != Permitted {
		t.Fatal("change affected wrong permission")
	}
	if f.snap(alias).Decide(request("pause"), gates).Status == Permitted {
		t.Fatal("rollback resurrected suspension")
	}
	if f.snap(first).Decide(request("pause"), gates).Status != Permitted {
		t.Fatal("unchanged installation lost approval")
	}
	compare(alias, propose("reapprove", "pause", ""), request("pause"), Permitted)
	// The operator has observed a full change and rollback while the panel
	// was offline. This first request must already deny the returning control.
	alias.Departures = map[string]string{"pause": "rollout-2"}
	if f.snap(alias).Decide(request("pause"), gates).Status == Permitted ||
		f.snap(alias).Decide(request("resume"), gates).Status != Permitted ||
		f.snap(first).Decide(request("pause"), gates).Status != Permitted {
		t.Fatal("disconnected rollout changed the wrong effective grants")
	}
	// Rejecting a proposal leaves the suspension in force. Without a
	// reviewed implementation this command is unavailable even to an admin.
	compare(alias, propose("reject", "", ""), request("pause"), Unavailable)
	compare(alias, propose("reapprove", "pause", ""), request("pause"), Permitted)
	alias.Departures["pause"] = "rollout-4"
	if f.snap(alias).Decide(request("pause"), gates).Status == Permitted {
		t.Fatal("previous review acknowledged a second unseen rollback")
	}
	c.BaseRoleAdditions = nil
	compare(first, propose("approve", "", ""), request("pause"), Denied)
	// A release retargeting declarations to Viewer can be observed, but its
	// proposed effect has no authority until another protected approval.
	c.BaseRoleAdditions = []sa.BaseContribution{{BaseRole: "viewer", Permissions: []string{"pause"}}}
	viewer := first
	viewer.Name, viewer.UID = "untargeted-viewer", "viewer-uid"
	f.direct(viewer, "viewer")
	if f.snap(viewer).Decide(request("pause"), gates).Status == Permitted {
		t.Fatal("an unseen base retarget became active without approval")
	}
	if f.snap(alias).Decide(request("resume"), gates).Status != Permitted {
		t.Fatal("accepted removal erased the independently inherited Match referee control")
	}
	save(propose("withdraw", "", ""))
	if f.snap(alias).Decide(request("resume"), gates).Status == Permitted {
		t.Fatal("withdrawn source survived on alias")
	}
}
