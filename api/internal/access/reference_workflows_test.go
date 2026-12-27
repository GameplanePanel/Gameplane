package access

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

func TestMemberOptionsIdentifyVisibleSources(t *testing.T) {
	f := newPolicy(t)
	tgt := target("arena")
	tgt.Cluster = "chicago"
	f.binding(tgt, "scorekeepers", "*", "")
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('scorekeepers','servers:inventory')")
	f.exec("INSERT INTO server_access_roles(id,name,grants) SELECT 'match-viewer','Match viewer',grants FROM server_access_roles WHERE id='viewer'")
	f.exec("INSERT INTO server_access_roles(id,name,grants) SELECT 'match-observer','Match viewer',grants FROM server_access_roles WHERE id='viewer'")
	f.binding(tgt, "namespace-staff", tgt.Namespace, tgt.NamespaceUID, "match-viewer", "match-observer")
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('namespace-staff','servers:read')")
	f.binding(tgt, "stale", tgt.Namespace, "replaced-namespace", "viewer")
	f.exec("INSERT INTO users(id,username,role) VALUES (49,'Admin','admin')")
	f.exec("INSERT INTO user_role_bindings(user_id,role_name,binding_kind) VALUES (49,'admin','primary')")

	check := func(actor Snapshot, want []MemberSource) {
		t.Helper()
		var opts MemberOptions
		if err := opts.readMemberSources(t.Context(), f.replica.DB, actor); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(opts.Inherited, want) {
			t.Fatalf("inherited = %+v, want %+v", opts.Inherited, want)
		}
	}
	self := []MemberSource{
		{Username: "Alex", Role: "scorekeepers", BindingRole: "scorekeepers", Kind: "cluster", Scope: "chicago/*"},
		{Username: "Alex", Role: "Match viewer", RoleID: "match-observer", BindingRole: "namespace-staff", Kind: "namespace", Scope: "chicago/games"},
		{Username: "Alex", Role: "Match viewer", RoleID: "match-viewer", BindingRole: "namespace-staff", Kind: "namespace", Scope: "chicago/games"},
	}
	check(f.snap(tgt), self)
	check(Snapshot{UserID: 49, Target: tgt, PrimaryAdmin: true}, append([]MemberSource{
		{Username: "Admin", Role: "admin", BindingRole: "admin", Kind: "panel", Scope: "local/*"},
	}, self...))
}

func TestMemberOptionAvailabilityRequiresFeatureOrRequest(t *testing.T) {
	f := newPolicy(t)
	tgt := target("arena")
	actor := Snapshot{Target: tgt, UserID: alex, enabled: true, PrimaryAdmin: true}
	server := Server{Target: tgt, Object: &unstructured.Unstructured{Object: map[string]any{}}}
	server.templateSpec = map[string]any{"consoleMode": "pty"}
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	options, err := Options(ctx, f.replica.DB, server, actor)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ action, status, hint string }{
		{"power.restart", Permitted, ""},
		{"console.send", Permitted, ""},
		{"power.wake", Unavailable, "wake-disabled"},
		{"members.invite", Unavailable, "member"},
	} {
		index := slices.IndexFunc(options.Decisions, func(d Decision) bool { return d.Request.Action == tc.action })
		if index < 0 {
			t.Fatalf("%s missing from options", tc.action)
		}
		d := options.Decisions[index]
		if d.Status != tc.status || d.AvailabilityHint != tc.hint {
			t.Errorf("%s has status %q and hint %q", tc.action, d.Status, d.AvailabilityHint)
		}
		actual := actor.Decide(d.Request, server.Gates(ctx))
		if actual.Status != d.Status || actual.AvailabilityHint != "" {
			t.Errorf("runtime decision for %s = %+v", tc.action, actual)
		}
	}
}

func TestReferenceAllowlistAndBanOnMinecraft(t *testing.T) {
	f := newPolicy(t)
	tgt := target("minecraft")
	tgt.Template = "installed-minecraft"
	file, err := os.ReadFile(filepath.Join("..", "..", "..", "modules", "minecraft-java", "template.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := yaml.YAMLToJSON(file)
	if err != nil {
		t.Fatal(err)
	}
	var tmpl unstructured.Unstructured
	if err := tmpl.UnmarshalJSON(data); err != nil {
		t.Fatal(err)
	}
	spec, _, err := unstructured.NestedMap(tmpl.Object, "spec")
	if err != nil {
		t.Fatal(err)
	}
	srv := Server{Target: tgt, templateSpec: spec}
	g := srv.Gates(auth.WithUser(t.Context(), &auth.User{ID: alex}))
	f.direct(tgt, "", sa.Grant{Action: "server.view"})
	check := func(allow, deny string, prerequisites ...string) {
		t.Helper()
		grants := []sa.Grant{{Action: "server.view"}, {Action: allow}}
		for _, id := range prerequisites {
			grants = append(grants, sa.Grant{Action: id})
		}
		f.exec("UPDATE server_access_memberships SET grants=? WHERE user_id=?", grantsJSON(t, grants), alex)
		s := f.snap(tgt)
		if p, n := s.Decide(req(allow), g), s.Decide(req(deny), g); p.Status != Permitted || n.Status == Permitted {
			t.Fatalf("permitted %+v; adjacent %+v", p, n)
		}
	}
	check("allowlist.view", "allowlist.add")
	check("allowlist.add", "allowlist.remove", "allowlist.view")
	check("allowlist.remove", "players.ban", "allowlist.view")
	check("players.kick", "players.ban", "players.roster")
	check("players.ban", "players.identityDetails", "players.bans", "players.roster")
	check("players.unban", "players.kick", "players.bans")
}

// Every row uses a real direct assignment on one UID. The adjacent operation
// runs against the same verified inputs and the same persisted permission set.
func TestReferenceRecoveryAndScheduleDuties(t *testing.T) {
	f := newPolicy(t)
	tgt := target("arena")
	f.direct(tgt, "", sa.Grant{Action: "server.view"})
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"strategy": "volume-snapshot", "serverRef": map[string]any{"name": "arena"}}}}
	meta := []string{"server.view", "backups.view", "restores.view", "schedules.view"}
	tests := []struct {
		allow, deny string
		effects     []string
	}{
		{"backups.view", "backups.download", nil}, {"backups.create", "backups.delete", nil},
		{"backups.delete", "backups.create", nil}, {"backups.download", "restores.applyExisting", nil},
		{"restores.view", "restores.upload", nil}, {"restores.upload", "restores.applyExisting", nil},
		{"restores.applyExisting", "restores.createNew", nil}, {"restores.createNew", "restores.applyExisting", []string{"backups.download"}},
		{"schedules.view", "schedules.create", nil}, {"schedules.create", "schedules.edit", []string{"backups.create"}},
		{"schedules.edit", "schedules.retarget", []string{"backups.create"}}, {"schedules.retarget", "schedules.retention", []string{"backups.create"}},
		{"schedules.pause", "schedules.resume", []string{"backups.create"}}, {"schedules.resume", "schedules.pause", []string{"backups.create"}},
		{"schedules.retention", "schedules.delete", []string{"backups.create"}}, {"schedules.delete", "schedules.pause", nil},
	}
	for _, tc := range tests {
		t.Run(tc.allow, func(t *testing.T) {
			ids := append(slices.Clone(meta), tc.effects...)
			if !slices.Contains(ids, tc.allow) {
				ids = append(ids, tc.allow)
			}
			grants := make([]sa.Grant, 0, len(ids))
			for _, id := range ids {
				grants = append(grants, sa.Grant{Action: id})
			}
			ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
			if _, err := f.writer.DB.ExecContext(ctx, "UPDATE server_access_memberships SET grants=? WHERE user_id=?", grantsJSON(t, grants), alex); err != nil {
				t.Fatal(err)
			}
			snap, err := Load(ctx, f.replica, alex, tgt)
			if err != nil {
				t.Fatal(err)
			}
			b := Binding{Server: Server{Target: tgt}, Snapshot: snap}
			decide := func(id string) Decision { return RecoveryDecision(ctx, b, id, Projection(id), job, true) }
			if positive, adjacent := decide(tc.allow), decide(tc.deny); positive.Status != Permitted || adjacent.Status == Permitted {
				t.Fatalf("allowed %+v, adjacent %+v", positive, adjacent)
			}
			b.Snapshot, err = Load(ctx, f.replica, alex, target("sibling"))
			if err != nil {
				t.Fatal(err)
			}
			b.Server.Target = b.Snapshot.Target
			if d := decide(tc.allow); d.Status == Permitted {
				t.Fatalf("direct assignment reached sibling: %+v", d)
			}
		})
	}
}

func TestReferenceControlAndConsoleDuties(t *testing.T) {
	f := newPolicy(t)
	tgt := target("arena")
	f.direct(tgt, "", sa.Grant{Action: "server.view"})
	server := Server{Target: tgt, templateSpec: map[string]any{"rcon": map[string]any{"protocol": "source"}}, Object: &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"idle": map[string]any{"enabled": true}}}}}
	gates := server.Gates(auth.WithUser(t.Context(), &auth.User{ID: alex}))
	for _, pair := range [][2]string{{"power.start", "power.restart"}, {"power.stop", "power.start"}, {"power.restart", "power.stop"}, {"power.wake", "power.start"}, {"logs.live", "console.send"}, {"logs.history", "logs.download"}, {"logs.download", "logs.history"}, {"console.send", "power.restart"}} {
		t.Run(pair[0], func(t *testing.T) {
			allowed, adjacent := pair[0], pair[1]
			grants := []sa.Grant{{Action: "server.view"}, {Action: allowed}}
			if allowed == "console.send" {
				grants = append(grants, sa.Grant{Action: "logs.live"})
			}
			f.exec("UPDATE server_access_memberships SET grants=? WHERE user_id=?", grantsJSON(t, grants), alex)
			s := f.snap(tgt)
			decision := func(id string) Decision {
				return s.Decide(Request{Action: id, Operation: Projection(id)}, gates)
			}
			if p, n := decision(allowed), decision(adjacent); p.Status != Permitted || n.Status == Permitted {
				t.Fatalf("allowed %+v, adjacent %+v", p, n)
			}
		})
	}
}
