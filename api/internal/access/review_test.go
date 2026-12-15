package access

import (
	"encoding/json"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestBlockPreviewExpandsFleetFieldsAndFollowsDefinitionChanges(t *testing.T) {
	f := newPolicy(t)
	ctx := auth.WithUser(t.Context(), &auth.User{ID: alex})
	f.exec("INSERT INTO role_permissions(role_name,permission) VALUES ('assigned-only','servers:read'),('assigned-only','servers:write')")
	if err := f.writer.SetClusterRoleBinding(ctx, nil, alex, "local", "assigned-only"); err != nil {
		t.Fatal(err)
	}
	server := Server{
		Object: &unstructured.Unstructured{Object: map[string]any{}}, Target: target("arena"),
		image: "base:one", dataRoot: "/data",
		templateSpec: map[string]any{"game": "arena", "configSchema": []any{
			map[string]any{"name": "players", "type": "int"}, map[string]any{"name": "title", "type": "string"},
		}},
	}
	server.Target.Template = "trusted/arena"
	read := "settings.game.view"
	write := "settings.game.edit"
	req := func(action, field string) Request {
		return server.Request(action, sa.Selector{Field: field}, Projection(action))
	}
	scope := server.Target
	b := BlockRule{ID: "hold", SubjectUser: alex, Action: read, Cluster: scope.Cluster, RegistrationUID: scope.RegistrationUID,
		Namespace: scope.Namespace, NamespaceUID: scope.NamespaceUID, Server: scope.Name, ServerUID: scope.UID}
	preview := func(rule *BlockRule, gain bool, names ...string) {
		t.Helper()
		all, err := PreviewBlockImpact(ctx, f.replica.DB, alex, server.Target, b.ID, rule, server.Gates(ctx))
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, change := range all {
			r := change.After.Request
			if r.Action != read || change.Before.Status == change.After.Status {
				continue
			}
			if r != req(read, r.Selector.Field) || (change.After.Status == Permitted) != gain ||
				(change.Before.Status == Permitted) == gain || found[r.Selector.Field] {
				t.Fatalf("wrong field transition: %+v", change)
			}
			found[r.Selector.Field] = true
		}
		if len(found) != len(names) {
			t.Fatalf("got %v, want %v", found, names)
		}
		for _, name := range names {
			if !found[name] {
				t.Fatalf("missing impact on %s", name)
			}
		}
	}
	preview(&b, false, "title", "players")
	initial := req(read, "players")
	b.Selectors = []sa.Selector{initial.Selector}
	preview(&b, false, "players")
	raw, err := json.Marshal(b.Selectors)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('hold',?,'local','registration-a','games','namespace-a','arena','arena-uid','settings.game.view',?)`, alex, string(raw))
	server.image = "base:two"
	if current := req(read, "players"); current.Selector.Definition == "" || current.Selector.Definition == initial.Selector.Definition {
		t.Fatal("test image change did not change the effective definition")
	}
	preview(nil, true, "players")
	live := f.snap(server.Target)
	status(t, live, req(read, "players"), Denied)
	status(t, live, req(write, "players"), Denied)
	status(t, live, req(write, "title"), Permitted)
	if !live.SettingBlocked(server, "players", true) || live.CanCopySetting(ctx, server, read, "players", true) {
		t.Fatal("generic update or clone lifted the Block after release")
	}
	sibling := server.Target
	sibling.Name, sibling.UID = "nearby", "nearby-uid"
	status(t, f.snap(sibling), req(write, "players"), Permitted)
	f.exec("DELETE FROM access_blocks WHERE id='hold'")
	status(t, f.snap(server.Target), req(write, "players"), Permitted)
}

func TestReviewInventoryIgnoresHeartbeatAndBindsPolicyInputs(t *testing.T) {
	server := Server{
		Object:       &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"idle": map[string]any{"enabled": true}}}},
		Target:       Target{RegistrationUID: "reg", NamespaceUID: "ns", UID: "uid", OwnerID: 2},
		templateSpec: map[string]any{"game": "arena"},
	}
	digest := func(servers ...Server) string {
		t.Helper()
		v, err := ReviewInventory(servers)
		if err != nil || len(v) != 64 {
			t.Fatalf("invalid inventory digest: %v", err)
		}
		return v
	}
	initial := digest(server)
	server.Object.SetResourceVersion("2")
	server.Object.Object["status"] = map[string]any{"phase": "Running"}
	if digest(server) != initial || digest() == initial {
		t.Fatal("status changed the review or inventory removal did not")
	}
	for _, change := range []func(*Server){
		func(s *Server) { s.Target.OwnerID++ },
		func(s *Server) { s.Target.UID = "replacement" },
		func(s *Server) { s.Target.NamespaceUID = "replacement" },
		func(s *Server) { s.Target.RegistrationUID = "replacement" },
		func(s *Server) { s.templateSpec = map[string]any{"game": "other"} },
		func(s *Server) { s.Target.Unverified = map[string]bool{"permission": true} },
		func(s *Server) { s.Object.Object["spec"] = map[string]any{} },
	} {
		changed := server
		changed.Object = server.Object.DeepCopy()
		change(&changed)
		if digest(changed) == initial {
			t.Fatal("changed server input did not invalidate the review")
		}
	}
}
