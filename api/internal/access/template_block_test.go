package access

import "testing"

func TestUnavailableTemplateDoesNotDropRoleBlocks(t *testing.T) {
	for _, source := range []string{"direct", "inherited"} {
		t.Run(source, func(t *testing.T) {
			f := inventoryPolicy(t)
			arena := target("arena")
			arena.Template = "verified/cs2"
			arena.TemplateRoles = map[string]bool{"referee": true}
			arena.Definitions = map[string]string{}
			f.exec("INSERT INTO server_access_roles(id,name,template_identity,grants) VALUES ('referee','Referee',?,'[]')", arena.Template)
			// The independent Viewer's grant must never defeat a Block.
			f.binding(arena, "games-read", "games", "namespace-a", "viewer")
			if source == "direct" {
				f.direct(arena, "referee")
			} else {
				f.binding(arena, "matches", "games", "namespace-a", "referee")
			}
			f.exec(`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
    VALUES('blocked-referee','referee','local','registration-a','games','namespace-a','','','server.view','[]')`)
			s := f.snap(arena)
			status(t, s, req("server.view"), Denied)
			if !s.HasServerRole("referee") {
				t.Fatal("missing live role")
			}
			unavailable := arena
			unavailable.Template, unavailable.TemplateRoles, unavailable.Definitions = "", nil, nil
			other := arena
			other.Template = "verified/other"
			unassigned := target("unassigned")
			results, _ := inventoryReads(t, f, []Target{unavailable, other, unassigned})
			for _, snap := range []Snapshot{f.snap(unavailable), results[0]} {
				if snap.HasServerRole("referee") {
					t.Fatal("unverified template supplied positive authority")
				}
				denied := status(t, snap, req("server.view"), Denied)
				if len(denied.Blocks) != 1 || denied.Blocks[0].Role != "referee" {
					t.Fatalf("Block source lost: %+v", denied)
				}
				preview := snap.WithBlock("blocked-referee", nil)
				status(t, preview, req("server.view"), Permitted)
				proposed := BlockRule{SubjectRole: "referee", Cluster: arena.Cluster, RegistrationUID: arena.RegistrationUID, Namespace: arena.Namespace, NamespaceUID: arena.NamespaceUID, Action: "server.view"}
				status(t, preview.WithBlock("again", &proposed), req("server.view"), Denied)
			}
			status(t, results[1], req("server.view"), Permitted)
			if source == "direct" {
				status(t, results[2], req("server.view"), Permitted)
			} else {
				status(t, results[2], req("server.view"), Denied)
			}
			// Removal of a binding must also release its role-level Block.
			f.exec("DELETE FROM server_access_member_roles WHERE role_id='referee'")
			f.exec("DELETE FROM workload_role_inheritance WHERE server_role_id='referee'")
			status(t, f.snap(unavailable), req("server.view"), Permitted)
		})
	}
}
