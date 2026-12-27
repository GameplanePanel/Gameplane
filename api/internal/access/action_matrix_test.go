package access

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// These rows describe the minimum ordinary grants under a transport that has
// verified its own objects, paths or capabilities. Transport-specific fixtures
// exercise those guards. Every row also runs with that evidence withheld.
func TestOrdinaryActionMatrix(t *testing.T) {
	type row struct{ actions, views, adjacent string }
	rows := []row{
		{"server.view", "", "events.view"},
		{"events.view activity.view metrics.view", "", "logs.history"},
		{"power.start power.stop power.restart power.wake", "", "console.send"},
		{"logs.live logs.history logs.download", "", "console.send"},
		{"console.send", "logs.live", "actions.run"},
		{"players.count players.roster players.bans players.operators", "", "players.identityDetails"},
		{"players.identityDetails", "players.roster", "players.banDetails"},
		{"players.banDetails", "players.bans", "players.identityDetails"},
		{"players.kick", "players.roster", "players.ban"},
		{"players.ban", "players.bans players.roster", "players.unban"},
		{"players.unban", "players.bans", "players.ban"},
		{"allowlist.view", "", "allowlist.add"},
		{"allowlist.add", "allowlist.view", "allowlist.remove"},
		{"allowlist.remove", "allowlist.view", "allowlist.add"},
		{"actions.run", "", "console.send"},
		{"files.list files.stat files.read", "", "files.download"},
		{"files.download", "files.read", "files.write"},
		{"files.create files.mkdir", "files.list", "files.write"},
		{"files.write", "files.read", "files.create"},
		{"files.upload", "files.create files.list", "files.delete"},
		{"files.rename", "files.read files.list files.delete files.create", "files.write"},
		{"files.delete", "files.read", "files.rename"},
		{"files.archiveDownload", "files.list files.read files.download", "files.archiveCreate"},
		{"files.archiveCreate", "files.list files.read files.create", "files.archiveDownload"},
		{"sftp.connect", "files.list", "files.write"},
		{"content.view content.browse", "", "content.install"},
		{"content.install content.update", "content.view content.browse", "content.installUrl"},
		{"content.installUrl content.upload content.remove", "content.view", "content.packInstall"},
		{"content.packInstall content.packReplace", "content.view content.browse power.restart", "content.install"},
		{"content.packRemove", "content.view power.restart", "content.browse"},
		{"tunnelCredentials.replace", "settings.networking.view", "tunnelCredentials.remove"},
		{"tunnelCredentials.remove", "settings.networking.view", "tunnelCredentials.replace"},
		{"network.mappings.add network.mappings.remove", "settings.networking.view", "network.mappings.edit"},
		{"network.mappings.edit", "settings.networking.view", "network.mappings.remove"},
		{"backups.view restores.view schedules.view", "", "backups.create"},
		{"backups.create backups.delete", "backups.view", "backups.download"},
		{"backups.download", "backups.view", "restores.upload"},
		{"restores.upload", "restores.view", "restores.applyExisting"},
		{"restores.applyExisting", "restores.view", "restores.createNew"},
		{"restores.createNew", "backups.view backups.download restores.view", "restores.applyExisting"},
		{"schedules.create schedules.edit schedules.resume schedules.retention", "schedules.view backups.create backups.view", "schedules.retarget"},
		{"schedules.pause schedules.delete", "schedules.view", "schedules.resume"},
		{"schedules.retarget", "schedules.view backups.view backups.create", "schedules.resume"},
		{"members.view", "", "members.invite"},
		{"members.invite members.remove", "members.view", "members.edit"},
		{"members.edit", "members.view", "members.remove"},
	}
	for _, section := range strings.Fields("general version game resources networking environment lifecycle placement security") {
		base := "settings." + section
		rows = append(rows, row{base + ".view", "", base + ".edit"}, row{base + ".edit", base + ".view", "members.edit"})
	}
	f := newPolicy(t)
	game, sibling := target("arena"), target("sibling")
	var command sa.Selector
	for _, role := range sa.BaseRoleSeeds() {
		for _, grant := range role.Grants {
			if grant.Action == "actions.run" && len(grant.Selectors) > 0 {
				command = grant.Selectors[0]
			}
		}
	}
	if !sa.ReviewedCommand(command) {
		t.Fatal("missing reviewed command fixture")
	}
	game.Template, sibling.Template = command.Template, command.Template
	f.direct(game, "", sa.Grant{Action: "server.view"})
	f.direct(sibling, "", sa.Grant{Action: "server.view"})
	f.binding(game, "retained", game.Namespace, game.NamespaceUID)
	independent := map[string]string{
		"settings.general.edit": "servers:write",
		"players.kick":          "servers:write",
		"files.rename":          "servers:write",
		"schedules.resume":      "schedules:write",
		"restores.createNew":    "backups:restore",
	}
	selectGrant := func(id, subject string) sa.Grant {
		a, ok := sa.Lookup(id)
		if !ok {
			t.Fatalf("unknown action %s", id)
		}
		g := sa.Grant{Action: id}
		switch a.SelectorKind {
		case sa.ActionSelector:
			g.Selectors = []sa.Selector{command}
		case sa.PathSelector:
			g.Selectors = []sa.Selector{{Path: "config/server.cfg", Mode: "exact"}}
		case sa.FieldSelector:
			sel := sa.Selector{}
			switch {
			case strings.HasPrefix(subject, "tunnelCredentials."):
				sel.Field = "tunnel.credentials"
			case strings.HasPrefix(subject, "network.mappings."):
				sel.Field = "tunnel.frp.remotePorts"
			case len(sa.StaticFields(id)) > 0:
				sel.Field = sa.StaticFields(id)[0]
			default:
				sel = sa.Selector{Field: "players", Template: game.Template, Definition: "fixture-field"}
			}
			g.Selectors = []sa.Selector{sel}
		}
		return g
	}
	request := func(g sa.Grant, op sa.Operation) Request {
		r := Request{Action: g.Action, Operation: op}
		if len(g.Selectors) != 0 {
			r.Selector = g.Selectors[0]
		}
		return r
	}
	save := func(tgt Target, grants []sa.Grant) {
		f.exec("UPDATE server_access_memberships SET grants=? WHERE user_id=? AND server_uid=?", grantsJSON(t, grants), alex, tgt.UID)
	}
	seen := map[string]bool{}
	for _, tc := range rows {
		for _, id := range strings.Fields(tc.actions) {
			if seen[id] {
				t.Fatalf("duplicate matrix row: %s", id)
			}
			seen[id] = true
			t.Run(id, func(t *testing.T) {
				action, _ := sa.Lookup(id)
				deps := []sa.Grant{}
				if id != "server.view" {
					deps = append(deps, selectGrant("server.view", id))
				}
				for _, view := range strings.Fields(tc.views) {
					deps = append(deps, selectGrant(view, id))
				}
				chosen := selectGrant(id, id)
				save(game, deps)
				before := f.snap(game)
				save(game, append(slices.Clone(deps), chosen))
				after := f.snap(game)
				save(sibling, []sa.Grant{})
				other := f.snap(sibling)
				gates := Gates{Credential: func(Request) bool { return true }, Resolve: func(r Request, _ sa.Action) ([]Request, bool) {
					if r.Action != id {
						return nil, true
					}
					// Dynamic effects already verified by the transport must pass the
					// evaluator individually, including their scoped prerequisites.
					var effects []Request
					for _, g := range deps {
						if !slices.Contains(action.Required, g.Action) {
							effects = append(effects, request(g, Projection(g.Action)))
						}
					}
					return effects, true
				}}
				check := func(s Snapshot, r Request, want string) {
					t.Helper()
					got := s.Decide(r, gates)
					change := Preview(before, s, []Request{r}, gates)[0]
					if got.Status != want || !reflect.DeepEqual(got, change.After) || !reflect.DeepEqual(before.Decide(r, gates), change.Before) {
						t.Fatalf("%s %v: dispatch %+v, preview %+v, want %s", id, r.Operation, got, change, want)
					}
				}
				negative := selectGrant(tc.adjacent, tc.adjacent)
				check(after, request(negative, Projection(negative.Action)), Denied)
				for _, op := range action.Operations {
					req := request(chosen, op)
					check(before, req, Denied)
					check(after, req, Permitted)
					check(other, req, Denied)
					blocked := after
					blocked.blocks = []block{{id: "matrix", action: id, selectors: chosen.Selectors}}
					check(blocked, req, Denied)
				}
				req := request(chosen, Projection(id))
				if action.Check != "" {
					missing := gates
					missing.Resolve = nil
					if d := after.Decide(req, missing); d.Status != Unavailable {
						t.Fatalf("accepted missing transport evidence: %+v", d)
					}
				}
				if len(deps) > 0 {
					save(sibling, deps)
					save(game, []sa.Grant{chosen})
					check(f.snap(game), req, Denied)
					for i, dep := range deps {
						// Isolate this prerequisite. A grant on a sibling cannot
						// complete the action here, even when all other views match.
						remaining := slices.Delete(slices.Clone(deps), i, i+1)
						save(game, append(remaining, chosen))
						missing := f.snap(game)
						blocked := after
						blocked.blocks = []block{{id: "view-block", action: dep.Action, selectors: dep.Selectors}}
						for _, op := range append(slices.Clone(action.Operations), Projection(id)) {
							operation := request(chosen, op)
							check(missing, operation, Denied)
							check(blocked, operation, Denied)
						}
					}
				}
				if key := independent[id]; key != "" {
					f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('retained',?)", key)
					t.Cleanup(func() { f.exec("DELETE FROM role_permissions WHERE role_name='retained'") })
					save(game, append(slices.Clone(deps), chosen))
					both := f.snap(game)
					save(game, deps)
					remaining := f.snap(game)
					f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
						VALUES('held',?,?,?,?,?,?,?,?,'[]')`, alex, game.Cluster, game.RegistrationUID, game.Namespace, game.NamespaceUID, game.Name, game.UID, id)
					t.Cleanup(func() { f.exec("DELETE FROM access_blocks WHERE id='held'") })
					held := f.snap(game)
					for _, op := range action.Operations {
						r := request(chosen, op)
						check(both, r, Permitted)
						check(remaining, r, Permitted)
						check(held, r, Denied)
						diff := Preview(both, remaining, []Request{r}, gates)[0]
						if len(diff.Before.Grants) != 2 || len(diff.After.Grants) != 1 ||
							diff.After.Grants[0].Kind != "scoped-fleet" || diff.After.Grants[0].ID != key {
							t.Fatalf("%s %v lost the independent %s source: %+v", id, op, key, diff)
						}
					}
				}
			})
		}
	}
	for _, a := range sa.Catalog() {
		if !seen[a.ID] {
			t.Errorf("no matrix row for %s", a.ID)
		}
	}
	if len(seen) != 91 {
		t.Errorf("tested %d ordinary actions, want 91", len(seen))
	}
}
