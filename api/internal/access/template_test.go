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
	cs.Definitions["status"] = "review-1"
	status(t, f.snap(cs), req("server.view"), Denied)
	status(t, f.snap(alias), req("server.view"), Permitted)
	f.exec("UPDATE access_template_permissions SET approval_epoch=2")
	status(t, f.snap(cs), req("server.view"), Permitted)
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
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('assigned-only','servers:read')")
	status(t, f.snap(a), req("power.restart"), Permitted)
	r := field("settings.networking.edit", "hostname")
	status(t, f.snap(a), r, Denied)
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
