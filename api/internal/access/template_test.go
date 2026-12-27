package access

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestTemplateOnlyFutureInheritanceAndDurableWithdrawal(t *testing.T) {
	f := newPolicy(t)
	cs := target("current")
	cs.Template = "verified-source/cs2"
	cs.TemplateRoles = map[string]bool{"referee": true}
	cs.Definitions = map[string]string{"status": "review-1"}
	f.exec("INSERT INTO server_access_roles(id,name,template_identity,grants) VALUES ('referee','Match referee',?,'[]')", cs.Template)
	f.exec("INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch) VALUES (?,'status','review-1',?,1)", cs.Template, `{"action":"server.view"}`)
	f.exec("INSERT INTO access_template_role_permissions(role_id,template_identity,permission_id) VALUES('referee',?,'status')", cs.Template)
	f.binding(cs, "tournament", cs.Namespace, cs.NamespaceUID, "referee")
	for _, name := range []string{"current", "future"} {
		match := cs
		match.Name = name
		match.UID = name + "-id"
		d := status(t, f.snap(match), req("server.view"), Permitted)
		if len(d.Grants) != 1 || d.Grants[0].Kind != "template-role" {
			t.Fatal(d)
		}
		other := match
		other.Template = "verified-source/valheim"
		status(t, f.snap(other), req("server.view"), Denied)
	}
	alias := cs
	alias.Name = "another-install"
	alias.UID = "another-install-uid"
	status(t, f.snap(alias), req("server.view"), Permitted)
	unreadable := cs
	unreadable.Definitions = map[string]string{}
	unreadable.Unverified = map[string]bool{"status": true}
	status(t, f.snap(unreadable), req("server.view"), Denied)
	// An unavailable page cannot authorize access or manufacture evidence of
	// a change. Restoring the unchanged page restores the reviewed permission.
	status(t, f.snap(cs), req("server.view"), Permitted)
	cs.Definitions = map[string]string{"status": "changed"}
	s := f.snap(cs)
	status(t, s, req("server.view"), Denied)
	if len(s.Mismatches) != 1 {
		t.Fatalf("missing observed suspension: %+v", s)
	}
	if !s.SameAuthority(f.snap(cs)) || len(s.Mismatches) != 1 {
		t.Fatal("persisting a suspension changed already-denied permission or its evidence")
	}
	cs.Definitions["status"] = "review-1"
	status(t, f.snap(cs), req("server.view"), Denied)
	status(t, f.snap(alias), req("server.view"), Permitted)
	f.exec("UPDATE access_template_permissions SET approval_epoch=2")
	approved := f.snap(cs)
	status(t, approved, req("server.view"), Permitted)
	if s.SameAuthority(approved) {
		t.Fatal("reapproved template contribution ignored")
	}
	f.exec("DELETE FROM access_template_role_permissions")
	status(t, f.snap(cs), req("server.view"), Denied)
}

func TestDeclaredRecommendedIndependentAndCustomCopies(t *testing.T) {
	f := newPolicy(t)
	a := target("first")
	a.Template = "trusted/module"
	a.Definitions = map[string]string{"readonly": "review"}
	f.direct(a, "viewer")
	f.exec("INSERT INTO access_template_permissions VALUES(?,'readonly','review',?,1)", a.Template, `{"action":"logs.history"}`)
	for _, src := range []string{"declared", "recommendation"} {
		f.exec("INSERT INTO access_template_contributions VALUES(?,'viewer','readonly',?)", a.Template, src)
	}
	d := status(t, f.snap(a), req("logs.history"), Permitted)
	if len(d.Grants) != 2 {
		t.Fatal(d)
	}
	f.exec("DELETE FROM access_template_contributions WHERE source='declared'")
	d = status(t, f.snap(a), req("logs.history"), Permitted)
	if len(d.Grants) != 1 || d.Grants[0].Kind != "recommendation" {
		t.Fatal(d)
	}
	f.exec("INSERT INTO server_access_roles(id,name,grants) SELECT 'viewer-copy','Local copy',grants FROM server_access_roles WHERE id='viewer'")
	f.exec("UPDATE server_access_member_roles SET role_id='viewer-copy'")
	status(t, f.snap(a), req("logs.history"), Denied)
	status(t, f.snap(a), req("server.view"), Permitted)
}

func TestBaselineAndProtectedOwnerView(t *testing.T) {
	f := newPolicy(t)
	a := target("survival")
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('assigned-only','servers:write')")
	if err := f.writer.SetClusterRoleBinding(f.t.Context(), nil, alex, "local", "assigned-only"); err != nil {
		t.Fatal(err)
	}
	status(t, f.snap(a), req("power.restart"), Denied)
	r := field("settings.networking.edit", "hostname")
	status(t, f.snap(a), r, Denied)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('assigned-only','servers:read')")
	status(t, f.snap(a), req("power.restart"), Permitted)
	status(t, f.snap(a), r, Permitted)
	r.Operation.Name = "PUT /servers/{name}"
	status(t, f.snap(a), r, Permitted)
	r.Operation = sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/new-operation"}
	status(t, f.snap(a), r, Unavailable)
	status(t, f.snap(a), req("members.view"), Denied)
	if f.snap(a).OwnerAuthority(supported()) {
		t.Fatal("broad write acted as owner")
	}
	a.OwnerID = alex
	if !f.snap(a).OwnerAuthority(supported()) {
		t.Fatal("owner lost authority")
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('hold',?,'local','registration-a','games','namespace-a','survival','survival-uid','server.view','[]')`, alex)
	if f.snap(a).OwnerAuthority(supported()) {
		t.Fatal("blocked owner gained authority")
	}
}

func TestEffectiveTemplateViewPreservesDelegationCeiling(t *testing.T) {
	f := newPolicy(t)
	server := target("arena")
	view := Request{Action: "server.view", Operation: sa.Operation{Transport: "HTTP", Name: "GET /servers/{name}/template"}}
	check := func(want string) {
		t.Helper()
		actor := f.snap(server)
		status(t, actor, view, want)
		if actor.CanTransfer([]sa.Grant{{Action: "server.view"}}) != (want == Permitted) {
			t.Fatalf("owner=%d effective template and delegated server view disagree", server.OwnerID)
		}
		if actor.HasFleet("templates:read") {
			t.Fatal("server view granted the template catalog")
		}
	}
	check(Denied)
	server.OwnerID = alex
	check(Permitted)
	server.OwnerID = 0
	f.binding(server, "reader", server.Namespace, server.NamespaceUID)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('reader','servers:read')")
	check(Permitted)
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('hold',?,'local','registration-a','games','namespace-a','arena','arena-uid','server.view','[]')`, alex)
	server.OwnerID = alex
	check(Denied)
	if d := f.snap(server).Decide(view, supported()); len(d.Blocks) != 1 || d.Blocks[0].ID != "hold" {
		t.Fatalf("expected explicit view Block, got %+v", d)
	}
}

func TestTypedSettingsKeepTheSameFleetAndOwnerCeilings(t *testing.T) {
	f := newPolicy(t)
	server := target("arena")
	server.OwnerID = alex
	const generic = " /servers/{name}"
	for _, section := range []string{"general", "version", "game", "resources", "networking", "environment", "lifecycle", "placement", "security"} {
		typed := generic + "/settings/" + section
		for _, tc := range []struct{ method, verb, key string }{{"GET", "view", "servers:read"}, {"PUT", "edit", "servers:write"}} {
			r := Request{Action: "settings." + section + "." + tc.verb, Operation: sa.Operation{Transport: "HTTP", Name: tc.method + typed}}
			if baselineKey(r) != tc.key {
				t.Fatalf("missing %s on %v", tc.key, r)
			}
			r.Operation.Name = tc.method + generic + "/settings/unknown"
			if baselineKey(r) != "" {
				t.Fatal("unreviewed settings operation", r)
			}
		}
	}
	const typed = generic + "/settings/networking"
	view := field("settings.networking.view", "hostname")
	view.Operation.Name = "GET" + typed
	edit := field("settings.networking.edit", "hostname")
	owner := f.snap(server)
	status(t, owner, view, Permitted)
	status(t, owner, edit, Denied)
	if owner.CanTransfer([]sa.Grant{{Action: edit.Action, Selectors: []sa.Selector{edit.Selector}}}) {
		t.Fatal("ownership alone conveyed settings edits")
	}
	server.OwnerID = 0
	f.binding(server, "writer", server.Namespace, server.NamespaceUID)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('writer','servers:write')")
	status(t, f.snap(server), edit, Denied)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('writer','servers:read')")
	actor := f.snap(server)
	status(t, actor, view, Permitted)
	status(t, actor, edit, Permitted)
	for _, id := range []string{"network.mappings.add", "network.mappings.edit", "network.mappings.remove"} {
		r := Request{Action: id, Operation: edit.Operation}
		if baselineKey(r) != "servers:write" || len(actor.sources(r)) != 1 || len(owner.sources(r)) != 0 {
			t.Fatalf("mismatched mapping authority for %s", id)
		}
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('host',?,'local','registration-a','games','namespace-a','arena','arena-uid','settings.networking.view','[{"field":"hostname"}]')`, alex)
	actor = f.snap(server)
	status(t, actor, view, Denied)
	status(t, actor, edit, Denied)
}

func TestConsolePrerequisiteRequiresIndependentInputDuty(t *testing.T) {
	f := newPolicy(t)
	server := target("arena")
	f.binding(server, "reader", server.Namespace, server.NamespaceUID)
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('reader','servers:read')")
	for _, route := range []string{"/ws/servers/{name}/console", "/ws/servers/{name}/console-pty"} {
		live := Request{Action: "logs.live", Operation: sa.Operation{Transport: "WebSocket", Name: route}}
		send := Request{Action: "console.send", Operation: live.Operation}
		reader := f.snap(server)
		status(t, reader, live, Permitted)
		status(t, reader, send, Denied)
		if !reader.CanTransfer([]sa.Grant{{Action: live.Action}}) || reader.CanTransfer([]sa.Grant{{Action: send.Action}}) {
			t.Fatal("log reader conveyed the wrong console duties")
		}
		f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('reader','servers:console')")
		actor := f.snap(server)
		status(t, actor, send, Permitted)
		if !actor.CanTransfer([]sa.Grant{{Action: send.Action}}) {
			t.Fatal("console operator cannot convey covered console duty")
		}
		for _, blocked := range []string{live.Action, send.Action} {
			f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
				VALUES('console',?,'local','registration-a','games','namespace-a','arena','arena-uid',?,'[]')`, alex, blocked)
			status(t, f.snap(server), send, Denied)
			f.exec("DELETE FROM access_blocks WHERE id='console'")
		}
		f.exec("DELETE FROM role_permissions WHERE role_name='reader' AND permission='servers:console'")
	}
}

func TestScopeBlocksChecksRoleSubjectsAndPrerequisite(t *testing.T) {
	f := newPolicy(t)
	one := target("one")
	two := target("two")
	f.direct(one, "viewer")
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('host','viewer','local','registration-a','games','namespace-a','two','two-uid','settings.networking.view','[{"field":"hostname"}]')`)
	sel := []sa.Selector{{Field: "hostname"}}
	g := []sa.Grant{{Action: "settings.networking.edit", Selectors: sel}}
	sc := scope.WorkloadIdentity{Cluster: two.Cluster, RegistrationUID: two.RegistrationUID, Namespace: two.Namespace, NamespaceUID: two.NamespaceUID}
	check := func(want int, keys ...string) {
		t.Helper()
		sources, err := ScopeBlocks(t.Context(), f.replica.DB, alex, sc, g, keys...)
		if err != nil || len(sources) != want {
			t.Fatalf("scope blocks %v %v want %d", sources, err, want)
		}
	}
	check(0)
	f.direct(two, "viewer")
	check(1)
	g[0].Selectors = []sa.Selector{{Field: "sourceRanges"}}
	check(0)
	check(1, "servers:write")
}
