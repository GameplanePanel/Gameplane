package access

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

const alex int64 = 39

type fixture struct {
	t               *testing.T
	writer, replica *db.Store
}

func newPolicy(t *testing.T) fixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "panel.db")
	open := func() *db.Store {
		s, err := db.Open(t.Context(), "sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	f := fixture{t, open(), open()}
	if err := f.writer.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	f.exec("INSERT INTO roles(name) VALUES ('assigned-only')")
	f.exec("INSERT INTO users(id,username,role) VALUES (?,?,?)", alex, "Alex", "assigned-only")
	return f
}

func (f fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.writer.DB.ExecContext(f.t.Context(), query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) snap(t Target) Snapshot {
	f.t.Helper()
	s, err := Load(f.t.Context(), f.replica, alex, t)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func grantsJSON(t *testing.T, grants []sa.Grant) string {
	t.Helper()
	data, err := json.Marshal(grants)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f fixture) direct(t Target, role string, grants ...sa.Grant) {
	f.t.Helper()
	f.exec(`INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
		VALUES(?,?,?,?,?,?,?,?)`, alex, t.Cluster, t.Namespace, t.Name, t.RegistrationUID, t.NamespaceUID, t.UID, grantsJSON(f.t, grants))
	if role != "" {
		f.exec(`INSERT INTO server_access_member_roles(user_id,registration_uid,namespace_uid,server_uid,role_id) VALUES(?,?,?,?,?)`, alex, t.RegistrationUID, t.NamespaceUID, t.UID, role)
	}
}

func (f fixture) binding(target Target, name, namespace, uid string, roles ...string) {
	f.t.Helper()
	f.exec("INSERT INTO roles(name) VALUES (?)", name)
	f.exec(`INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
		VALUES(?,?,?,?,'workload',?,?)`, alex, name, target.Cluster, namespace, target.RegistrationUID, uid)
	for _, role := range roles {
		f.exec("INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES(?,?)", name, role)
	}
}

func target(name string) Target {
	return Target{Cluster: "local", RegistrationUID: "registration-a", Namespace: "games", NamespaceUID: "namespace-a", Name: name, UID: name + "-uid"}
}

func req(id string) Request { return Request{Action: id, Operation: Projection(id)} }

func field(id, key string) Request {
	return Request{Action: id, Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/networking"}, Selector: sa.Selector{Field: key}}
}

// Test adapters explicitly implement the supported operations on these games.
// The evaluator denies an unimplemented capability, even to the owner/admin.
func supported() Gates {
	return Gates{
		Credential: func(Request) bool { return true },
		Resolve: func(_ Request, a sa.Action) ([]Request, bool) {
			switch a.Check {
			case "redacted-field", "redacted-uid-projection", "all-changed-fields-and-effects", "confined-path", "replace-existing-file", "console-transport":
				return nil, true
			default:
				return nil, false
			}
		},
	}
}

func status(t *testing.T, s Snapshot, r Request, want string) Decision {
	t.Helper()
	d := s.Decide(r, supported())
	if d.Status != want {
		t.Fatalf("%s %s: want %s, got %+v", s.Target.Name, r.Action, want, d)
	}
	return d
}

func TestSameAuthorityRequiresCurrentServerAndEffectiveGrants(t *testing.T) {
	f := newPolicy(t)
	a := target("live")
	f.direct(a, "power-user")
	f.binding(a, "staff", a.Namespace, a.NamespaceUID, "viewer")
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('staff','servers:read'),('staff','servers:write')")
	before := f.snap(a)
	if !before.SameAuthority(f.snap(a)) {
		t.Fatal("unchanged independent reads disagree")
	}
	for _, change := range []func(*Snapshot){
		func(s *Snapshot) { s.Target.UID = "replacement" },
		func(s *Snapshot) { s.Target.OwnerID = alex },
		func(s *Snapshot) { s.UserID++ },
		func(s *Snapshot) { s.PrimaryAdmin = true },
	} {
		current := f.snap(a)
		change(&current)
		if before.SameAuthority(current) {
			t.Fatalf("changed caller or target accepted: %+v", current)
		}
	}
	checkChanged := func() {
		t.Helper()
		current := f.snap(a)
		if before.SameAuthority(current) || current.SameAuthority(before) {
			t.Fatalf("policy change ignored: %+v -> %+v", before, current)
		}
		before = current
	}
	f.exec("DELETE FROM role_permissions WHERE role_name='staff' AND permission='servers:write'")
	checkChanged()
	f.exec("DELETE FROM server_access_member_roles WHERE user_id=?", alex)
	checkChanged()
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('block','viewer','local','registration-a','games','namespace-a','server.view','[]')`)
	checkChanged()
	f.exec("DELETE FROM workload_role_inheritance WHERE role_name='staff'")
	checkChanged()
	f.exec("UPDATE users SET suspended=1 WHERE id=?", alex)
	checkChanged()
	if before.SameAuthority(f.snap(a)) || (Snapshot{}).SameAuthority(Snapshot{}) {
		t.Fatal("invalid snapshots matched")
	}
}

func TestSameAuthorityWithAdminAndReviewedSelectors(t *testing.T) {
	f := newPolicy(t)
	a := target("reviewed")
	a.Template = fileOrigin
	a.Definitions = map[string]string{"config": "v1", "other": "unchanged"}
	f.saveMapping(f.nextMapping(fileMapping("v1", "files.read", "config", "subtree"), 1))
	custom := sa.Grant{
		Action:             "files.read",
		TemplatePermission: &sa.PermissionReference{Template: fileOrigin, ID: "config", Definition: "v1"},
		Selectors:          []sa.Selector{{Template: fileOrigin, Definition: "v1", Path: "config/a", Mode: "exact"}},
	}
	f.direct(a, "", custom)
	f.binding(a, "zone", "*", "", "viewer", "power-user")
	f.binding(a, "games", a.Namespace, a.NamespaceUID, "viewer")
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('zone','servers:write'),('games','servers:read')")
	f.exec("UPDATE users SET role='admin' WHERE id=?", alex)
	f.exec("INSERT INTO user_role_bindings(user_id,role_name,binding_kind) VALUES (?,'admin','primary')", alex)
	original := f.snap(a)
	if !original.PrimaryAdmin || !original.HasServerRole("viewer") || !original.HasServerRole("power-user") {
		t.Fatalf("missing primary or inherited authority: %+v", original)
	}
	// Different insertion orders in maps and SQL must produce the same decision inputs.
	a.Definitions = map[string]string{"other": "unchanged", "config": "v1"}
	f.exec("DELETE FROM workload_role_inheritance WHERE role_name='zone'")
	f.exec("INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES ('zone','power-user'),('zone','viewer')")
	if !original.SameAuthority(f.snap(a)) {
		t.Fatal("unchanged assignments compared differently after reordering")
	}
	custom.Selectors[0].Path = "config/b"
	f.exec("UPDATE server_access_memberships SET grants=? WHERE user_id=?", grantsJSON(t, []sa.Grant{custom}), alex)
	current := f.snap(a)
	if original.SameAuthority(current) {
		t.Fatal("a changed selected path reused its old review")
	}
	f.exec("DELETE FROM user_role_bindings WHERE user_id=? AND binding_kind='primary'", alex)
	if downgraded := f.snap(a); downgraded.PrimaryAdmin || current.SameAuthority(downgraded) {
		t.Fatal("lost primary administrator binding ignored")
	}
}

func TestAlexAndImmutableTargetsAcrossReplicas(t *testing.T) {
	f := newPolicy(t)
	survival, staging, production := target("survival"), target("staging"), target("production")
	f.direct(survival, "power-user")
	network := []sa.Selector{{Field: "hostname"}}
	f.direct(staging, "", sa.Grant{Action: "server.view"}, sa.Grant{Action: "settings.networking.view", Selectors: network}, sa.Grant{Action: "settings.networking.edit", Selectors: network})
	status(t, f.snap(survival), req("power.restart"), Permitted)
	status(t, f.snap(staging), field("settings.networking.edit", "hostname"), Permitted)
	status(t, f.snap(staging), field("settings.networking.edit", "sourceRanges"), Denied)
	status(t, f.snap(staging), req("power.restart"), Denied)
	status(t, f.snap(production), req("server.view"), Denied)
	replacement := survival
	replacement.UID = "replacement-uid"
	status(t, f.snap(replacement), req("power.restart"), Denied)

	before := f.snap(survival)
	f.exec("DELETE FROM server_access_member_roles WHERE user_id=? AND server_uid=?", alex, survival.UID)
	after := f.snap(survival)
	diff := Preview(before, after, []Request{req("server.view"), req("power.restart")}, supported())
	if len(diff) != 2 {
		t.Fatalf("expected both revoked actions, got %+v", diff)
	}
	for _, d := range diff {
		if d.Before.Status != Permitted || d.After.Status != Denied {
			t.Fatalf("revoke diff: %+v", d)
		}
	}
	status(t, f.snap(staging), field("settings.networking.edit", "hostname"), Permitted)
}

func TestPendingOwnerAndMemberCannotExerciseServerAuthority(t *testing.T) {
	f := newPolicy(t)
	member, owner := target("member"), target("owner")
	f.direct(member, "power-user")
	f.binding(member, "staff", member.Namespace, member.NamespaceUID, "viewer")
	f.binding(member, "inventory", "*", "")
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES('inventory','servers:inventory')")
	checkSources := func(want int) {
		t.Helper()
		var options MemberOptions
		if err := options.readMemberSources(t.Context(), f.replica.DB, Snapshot{Target: member, UserID: 40, PrimaryAdmin: true}); err != nil {
			t.Fatal(err)
		}
		if len(options.Inherited) != want {
			t.Fatalf("inherited sources %+v, want %d", options.Inherited, want)
		}
	}
	owner.OwnerID = alex
	checkSources(2)
	status(t, f.snap(member), req("power.restart"), Permitted)
	status(t, f.snap(owner), req("members.view"), Permitted)
	f.exec("INSERT INTO users(id,username,role) VALUES(40,'issuer','admin')")
	f.exec(`INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,primary_role,targets)
		SELECT id,40,'','','',COALESCE(email,''),session_epoch,role,'[]' FROM users WHERE id=?`, alex)
	status(t, f.snap(member), req("power.restart"), Denied)
	status(t, f.snap(owner), req("members.view"), Denied)
	checkSources(0)
	preview, err := loadPolicy(t.Context(), f.replica.DB, alex, member, policyChange{previewReactivation: true})
	if err != nil {
		t.Fatal(err)
	}
	status(t, preview, req("power.restart"), Permitted)
	status(t, f.snap(member), req("power.restart"), Denied)
}

func TestInheritedRolesBlocksAndReplacement(t *testing.T) {
	f := newPolicy(t)
	old, future := target("old"), target("new")
	f.exec("INSERT INTO server_access_roles(id,name,grants) SELECT 'routine','Routine',grants FROM server_access_roles WHERE id='power-user'")
	f.binding(old, "game-maintenance", "*", "", "routine")
	f.binding(old, "namespace-reader", old.Namespace, old.NamespaceUID, "viewer")
	f.direct(old, "viewer")
	before := status(t, f.snap(old), req("server.view"), Permitted)
	if len(before.Grants) != 3 {
		t.Fatal(before)
	}
	status(t, f.snap(future), req("power.restart"), Permitted)
	f.exec("UPDATE server_access_roles SET retired=1 WHERE id='routine'") // Existing refs survive retirement.
	status(t, f.snap(future), req("power.restart"), Permitted)
	f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('block','viewer','local','registration-a','games','namespace-a','old','old-uid','server.view','[]')`)
	old.OwnerID = alex
	status(t, f.snap(old), req("power.restart"), Denied)
	status(t, f.snap(old), req("server.view"), Denied)
	status(t, f.snap(future), req("power.restart"), Permitted)
	replacement := old
	replacement.UID = "new-uid"
	d := status(t, f.snap(replacement), req("server.view"), Denied)
	if len(d.Blocks) != 1 || d.Blocks[0].Kind != "stale-block" {
		t.Fatal(d)
	}
	// A namespace replacement loses its exact Viewer assignment, including
	// its role-subject Block. The independent whole-cluster role still covers it.
	replacement.NamespaceUID = "namespace-b"
	status(t, f.snap(replacement), req("server.view"), Permitted)
	f.exec(`UPDATE access_blocks SET subject_role=NULL,subject_user=? WHERE id='block'`, alex)
	status(t, f.snap(replacement), req("server.view"), Denied)
	f.exec("DELETE FROM access_blocks")
	status(t, f.snap(replacement), req("power.restart"), Permitted)
	replacement.RegistrationUID = "registration-b"
	replacement.OwnerID = 0
	status(t, f.snap(replacement), req("power.restart"), Denied)
	f.exec("DELETE FROM workload_role_inheritance WHERE role_name='game-maintenance'")
	status(t, f.snap(future), req("power.restart"), Denied)
	status(t, f.snap(old), req("events.view"), Permitted)
	f.exec("UPDATE users SET suspended=1 WHERE id=?", alex)
	status(t, f.snap(old), req("server.view"), Denied)
}

func TestWholeClusterInheritanceAcrossNewNamespace(t *testing.T) {
	f := newPolicy(t)
	first := target("match")
	f.direct(first, sa.Viewer)
	f.binding(first, "referees", first.Namespace, first.NamespaceUID, sa.PowerUser)
	f.binding(first, "observers", "*", "", sa.Viewer)
	created := target("later")
	created.Namespace, created.NamespaceUID = "tournament", "new-namespace"
	visible := status(t, f.snap(created), req("server.view"), Permitted)
	if len(visible.Grants) != 1 || visible.Grants[0].ID != "observers" {
		t.Fatalf("new namespace inherited outside its placement: %+v", visible.Grants)
	}
	status(t, f.snap(created), req("power.restart"), Denied)
	other := created
	other.Cluster, other.RegistrationUID = "paired", "registration-b"
	status(t, f.snap(other), req("server.view"), Denied)
	f.exec("DELETE FROM user_role_bindings WHERE role_name='observers'")
	status(t, f.snap(created), req("server.view"), Denied)
	status(t, f.snap(first), req("power.restart"), Permitted)
	remaining := status(t, f.snap(first), req("server.view"), Permitted)
	if len(remaining.Grants) != 2 || !slices.ContainsFunc(remaining.Grants, func(source Source) bool {
		return source.Kind == "direct-role" && source.Role == sa.Viewer
	}) {
		t.Fatalf("independent direct and scoped grants changed: %+v", remaining.Grants)
	}
}

func TestScopedViewAndEffectChecks(t *testing.T) {
	f := newPolicy(t)
	a := target("a")
	b := target("b")
	network := []sa.Selector{{Field: "hostname"}, {Field: "sourceRanges"}}
	f.direct(a, "", sa.Grant{Action: "settings.networking.edit", Selectors: network})
	f.direct(b, "", sa.Grant{Action: "settings.networking.view", Selectors: network})
	f.binding(a, "visibility", "*", "", "viewer")
	status(t, f.snap(a), field("settings.networking.edit", "hostname"), Denied)
	f.exec("INSERT INTO server_access_roles(id,name,grants) VALUES('network-reads','Networking reads',?)", grantsJSON(t, []sa.Grant{{Action: "settings.networking.view", Selectors: network}}))
	f.exec("INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES('visibility','network-reads')")
	status(t, f.snap(a), field("settings.networking.edit", "hostname"), Permitted)
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors)
		VALUES('host',?,'local','registration-a','games','namespace-a','settings.networking.view','[{"field":"hostname"}]')`, alex)
	d := status(t, f.snap(a), field("settings.networking.edit", "hostname"), Denied)
	if !slices.Contains(d.Missing, "settings.networking.view") {
		t.Fatal(d)
	}
	status(t, f.snap(a), field("settings.networking.edit", "sourceRanges"), Permitted)
	g := supported()
	g.Credential = func(r Request) bool { return r.Action != "settings.networking.view" }
	if got := f.snap(a).Decide(field("settings.networking.edit", "sourceRanges"), g); got.Status != Denied {
		t.Fatal(got)
	}
	g.Resolve = nil
	if got := f.snap(a).Decide(field("settings.networking.edit", "sourceRanges"), g); got.Status != Unavailable {
		t.Fatal(got)
	}
}

func TestTemplateBlockSurvivesDefinitionChange(t *testing.T) {
	const action = "settings.game.view"
	old := sa.Selector{Field: "players", Template: "arena", Definition: "v1"}
	grant := sa.Grant{Action: action, Selectors: []sa.Selector{old}}
	s := Snapshot{Target: target("server"), UserID: alex, enabled: true, PrimaryAdmin: true,
		allows: []assignment{{source: Source{Kind: "membership"}, grants: []sa.Grant{grant}}},
		blocks: []block{{id: "hold", action: action, selectors: grant.Selectors}},
	}
	for _, tc := range []struct {
		name, template, field, definition, blockKind string
		stale, granted                               bool
	}{
		{"original", "arena", "players", "v1", "block", false, true},
		{"updated", "arena", "players", "v2", "block", false, false},
		{"adjacent field", "arena", "title", "v2", "", false, false},
		{"other template", "other", "players", "v2", "", false, false},
		{"replacement", "other", "players", "v2", "stale-block", true, false},
		{"replacement adjacent field", "other", "title", "v2", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s.Target.Template = tc.template
			s.blocks[0].stale = tc.stale
			r := Request{Action: action, Operation: Projection(action), Selector: sa.Selector{
				Field: tc.field, Template: tc.template, Definition: tc.definition,
			}}
			d := s.Decide(r, supported())
			if tc.blockKind == "" {
				if d.Status != Permitted || len(d.Blocks) != 0 {
					t.Fatal(d)
				}
			} else if d.Status != Denied || len(d.Blocks) != 1 || d.Blocks[0].Kind != tc.blockKind {
				t.Fatal(d)
			}
			if got := slices.Contains(d.Grants, Source{Kind: "membership"}); got != tc.granted {
				t.Fatalf("membership grant present = %t, want %t", got, tc.granted)
			}
		})
	}
}
