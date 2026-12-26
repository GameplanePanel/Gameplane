package serveraccess

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func actionNames(role Role) []string {
	ids := make([]string, 0, len(role.Grants))
	for _, g := range role.Grants {
		ids = append(ids, g.Action)
	}
	slices.Sort(ids)
	return ids
}

func selected(t *testing.T, role Role, action string) Grant {
	t.Helper()
	for _, grant := range role.Grants {
		if grant.Action == action {
			return grant
		}
	}
	t.Fatalf("role %s has no %s", role.ID, action)
	return Grant{}
}

func TestReleaseCatalogAndSeeds(t *testing.T) {
	catalog := Catalog()
	if len(catalog) != 91 {
		t.Fatalf("catalog has %d actions", len(catalog))
	}
	var all []string
	for _, a := range catalog {
		all = append(all, a.ID)
		if len(a.Operations) == 0 {
			t.Errorf("%s has no operation mappings", a.ID)
		}
		if !slices.Equal(a.Fields, StaticFields(a.ID)) {
			t.Errorf("%s advertises fields %v, want %v", a.ID, a.Fields, StaticFields(a.ID))
		}
		if a.ID != "server.view" && !slices.Contains(a.Required, "server.view") {
			t.Errorf("%s lacks UID view", a.ID)
		}
		for _, dep := range a.Required {
			if _, ok := Lookup(dep); !ok || dep == a.ID {
				t.Errorf("%s invalid dependency %s", a.ID, dep)
			}
		}
	}
	roles := BaseRoleSeeds()
	if len(roles) != 4 {
		t.Fatalf("got %d roles", len(roles))
	}
	expect := [][]string{
		{"server.view", "events.view"},
		strings.Fields("server.view events.view power.start power.stop power.restart power.wake logs.live logs.history console.send"),
		strings.Fields("server.view events.view power.start power.stop power.restart power.wake logs.live logs.history console.send files.list files.stat files.read files.create files.write files.mkdir settings.general.view settings.general.edit"),
		all,
	}
	for i, id := range []string{"viewer", "power-user", "operator", "administrator"} {
		r := roles[i]
		slices.Sort(expect[i])
		if r.ID != id || !IsBaseRole(id) || !slices.Equal(actionNames(r), expect[i]) {
			t.Errorf("wrong seed for %s: %v", id, actionNames(r))
		}
		for _, g := range r.Grants {
			if err := ValidateGrant(g); err != nil {
				t.Errorf("%s: %v", id, err)
			}
			a, _ := Lookup(g.Action)
			if a.SelectorKind != NoSelector && len(g.Selectors) == 0 {
				t.Errorf("%s seed missing selectors for %s", id, g.Action)
			}
		}
	}
	for _, id := range []string{"*", "servers:write", "server.delete", "power.future", "owner", "admin"} {
		if _, ok := Lookup(id); ok || IsBaseRole(id) {
			t.Errorf("unexpected protected/future ID %q", id)
		}
	}
	roles[2].Grants[0].Action = "power.future"
	selected(t, roles[3], "files.write").Selectors[0].Path = "other"
	if !slices.Equal(actionNames(BaseRoleSeeds()[2]), expect[2]) || selected(t, BaseRoleSeeds()[3], "files.read").Selectors[0].Path != "." ||
		selected(t, BaseRoleSeeds()[3], "files.write").Selectors[0].Path != "." {
		t.Fatal("editing seed leaked to another seed or future installation")
	}
	a, _ := Lookup("console.send")
	a.Required[0] = "bad"
	a.Operations[0].Name = "bad"
	b, _ := Lookup("console.send")
	if !slices.Equal(b.Required, []string{"server.view", "logs.live"}) || b.Operations[0].Name == "bad" {
		t.Fatal("mutated console prerequisites or transport mapping")
	}
}

func TestViewAndEffectRequirements(t *testing.T) {
	for _, tc := range []struct{ id, deps, extra, field string }{
		{"power.restart", "server.view", "", ""},
		{"console.send", "server.view logs.live", "console-transport", ""},
		{"players.kick", "server.view players.roster", "supported-kick", ""},
		{"players.ban", "server.view players.bans", "supported-ban-and-roster-if-live", ""},
		{"players.unban", "server.view players.bans", "supported-unban", ""},
		{"members.invite", "server.view members.view", "delegation-ceiling-and-pending-review", ""},
		{"files.write", "server.view files.read", "replace-existing-file", ""},
		{"files.rename", "server.view", "both-paths-victim-and-descendants", ""},
		{"content.update", "server.view content.view content.browse", "approved-provider-project-version", ""},
		{"content.packInstall", "server.view content.view content.browse", "pack-diff-and-resulting-effects", ""},
		{"content.packReplace", "server.view content.view content.browse", "pack-diff-and-resulting-effects", ""},
		{"content.packRemove", "server.view content.view", "pack-diff-and-resulting-effects", ""},
		{"settings.security.edit", "server.view settings.security.view", "all-changed-fields-and-effects", ""},
		{"network.mappings.remove", "server.view settings.networking.view", "each-mapping-change", "tunnel.frp.remotePorts"},
		{"tunnelCredentials.replace", "server.view settings.networking.view", "credential-recipient", "tunnel.credentials"},
		{"backups.download", "server.view backups.view", "archive-capable-source", ""},
		{"restores.upload", "server.view restores.view", "bind-staging-to-destination", ""},
		{"restores.applyExisting", "server.view restores.view", "restore-uid-generation-source-and-destination", ""},
		{"restores.createNew", "server.view backups.view backups.download restores.view", "unused-name-and-provisioning", ""},
		{"schedules.retarget", "server.view schedules.view", "both-server-uids-destination-and-job-effects", ""},
	} {
		a, ok := Lookup(tc.id)
		if !ok || !slices.Equal(a.Required, strings.Fields(tc.deps)) || a.Check != tc.extra || a.ViewField != tc.field {
			t.Errorf("%s: %+v", tc.id, a)
		}
	}
}

func TestExactSeedSelectors(t *testing.T) {
	roles := BaseRoleSeeds()
	operator, admin := roles[2], roles[3]
	for _, action := range strings.Fields("files.list files.stat files.read files.create files.write files.mkdir") {
		g := selected(t, operator, action)
		if len(g.Selectors) != 1 {
			t.Fatal(g)
		}
		s := g.Selectors[0]
		if s.Template != officialSource+"team-fortress-2"+officialSigner || s.Path != "tf/cfg/motd_text.txt" || s.Mode != "exact" || s.Definition == "" || !g.Covers(s) {
			t.Fatalf("%s: %+v", action, s)
		}
		for _, key := range []string{"definition", "template", "sibling", "descendant", "parent"} {
			other := s
			switch key {
			case "definition":
				other.Definition += "-changed"
			case "template":
				other.Template = "team-fortress-2"
			case "sibling":
				other.Path = "tf/cfg/server.cfg"
			case "descendant":
				other.Path += "/nested"
			case "parent":
				other.Path = "tf/cfg"
			}
			if g.Covers(other) {
				t.Errorf("%s leaked %s", action, key)
			}
		}
	}
	for _, a := range []string{"settings.general.view", "settings.general.edit"} {
		if !reflect.DeepEqual(selected(t, operator, a).Selectors, []Selector{{Field: "description"}}) {
			t.Error(a)
		}
	}
	for _, g := range admin.Grants {
		a, _ := Lookup(g.Action)
		if a.SelectorKind == PathSelector && !reflect.DeepEqual(g.Selectors, []Selector{{Path: ".", Mode: "subtree"}}) {
			t.Error(g.Action)
		}
	}
	security := selected(t, admin, "settings.security.edit")
	for _, field := range []string{"runAsUser", "runAsGroup", "fsGroup", "volumeOwnershipCheck"} {
		if !security.Covers(Selector{Field: field}) {
			t.Error(field)
		}
	}
	if security.Covers(Selector{Field: "privileged"}) {
		t.Fatal("unreviewed security field")
	}
	command := selected(t, admin, "actions.run")
	if len(command.Selectors) != 1 || command.Selectors[0].ActionID != "broadcast" {
		t.Fatal(command)
	}
	changed := command.Selectors[0]
	changed.ActionID = "reload-config"
	if command.Covers(changed) {
		t.Fatal("unreviewed named command")
	}
}
