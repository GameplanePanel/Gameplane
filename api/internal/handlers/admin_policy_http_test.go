package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Separate sessions exercise the library, delegation, and protected Block
// recovery against the same SQL policy and actual workload identities.
func TestRoleAndBlockChangesThroughHTTP(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO roles(name) VALUES ('explicit-only')"); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	type login struct {
		id          int64
		token, csrf string
	}
	signin := func(name, role string) login {
		t.Helper()
		id := seedUserContext(ctx, t, store, name, role, "active-account-password")
		if err := store.SetClusterRoleBinding(ctx, nil, id, "local", role); err != nil {
			t.Fatal(err)
		}
		token, csrf, err := sessions.Create(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return login{id, token, csrf}
	}
	admin := signin("panel", "admin")
	owner := signin("owner", "explicit-only")
	reader := signin("observer", "explicit-only")
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO roles(name) VALUES ('root-responder')"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"security:rootOverrides:read", "security:rootOverrides:disable"} {
		if _, err := store.DB.ExecContext(ctx, "INSERT INTO role_permissions(role_name,permission) VALUES('root-responder',?)", key); err != nil {
			t.Fatal(err)
		}
	}
	responder := signin("responder", "root-responder")
	ns := scope.DefaultNamespace
	a := fleetObject("GameServer", ns, "survival", "uid-a")
	b := fleetObject("GameServer", ns, "staging", "uid-b")
	a.SetResourceVersion("5")
	b.SetResourceVersion("6")
	for _, obj := range []*unstructured.Unstructured{a, b} {
		obj.Object["spec"] = map[string]any{"security": map[string]any{"runAsUser": map[string]any{"value": int64(0)}}}
	}
	a.SetAnnotations(map[string]string{ownerIDAnnotation: fmt.Sprint(owner.id)})
	b.SetAnnotations(map[string]string{ownerIDAnnotation: fmt.Sprint(owner.id)})
	k := fleetTestClient(a, b)
	for name, id := range map[string]string{ns: "ns", metav1.NamespaceSystem: "cluster"} {
		if _, err := k.Typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID(id)}}, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	reg := kube.NewRegistry("local")
	reg.Set("local", k)
	reg.SetControlPlaneNamespace(secSetNamespace)
	if _, err := k.Typed.CoreV1().ConfigMaps(secSetNamespace).Create(ctx, secSetConfigMap("true"), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	newReplica := func() http.Handler {
		r := chi.NewRouter()
		r.Use(sessions.Authenticate)
		r.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, rbac.NewFileAccess(reg, reg)))
		auditor := audit.New(store)
		MountServerRoles(r, store, auditor)
		MountAccessBlocks(r, store, auditor)
		MountServerMembers(r, store, auditor)
		MountResources(r, reg, store)
		MountLifecycle(r, reg)
		MountOwnership(r, reg, store)
		MountSecuritySettings(r, reg, auditor)
		return r
	}
	first, second := newReplica(), newReplica()
	call := func(router http.Handler, u login, method, path string, body any, want int) string {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(data))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: u.token})
		req.Header.Set("X-Gameplane-CSRF", u.csrf)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: want %d, got %d %s", method, path, want, w.Code, w.Body)
		}
		return w.Body.String()
	}
	preview := func(path string, body map[string]any) string {
		t.Helper()
		delete(body, "preview")
		result := call(first, admin, "POST", path+"/preview", body, 200)
		var envelope struct{ Preview string }
		if err := json.Unmarshal([]byte(result), &envelope); err != nil || envelope.Preview == "" {
			t.Fatal("missing policy confirmation", err)
		}
		body["preview"] = envelope.Preview
		return result
	}
	roles := "/access/roles"
	rootPath := "/security-settings"
	count := func(want int) {
		t.Helper()
		data := call(first, responder, "GET", rootPath+"?preview=disable", nil, 200)
		var policy securitySettingsBody
		if err := json.Unmarshal([]byte(data), &policy); err != nil || policy.CanEnable || !policy.CanDisable || policy.RestartImpact == nil || policy.RestartImpact.VisibleServers != want || strings.Contains(data, "staging") {
			t.Fatalf("unexpected root policy projection %s (%v)", data, err)
		}
	}
	count(0)
	securityReader := map[string]any{"operation": "invite", "userId": responder.id, "grants": []any{map[string]string{"action": "server.view"}, map[string]any{"action": "settings.security.view", "selectors": []any{map[string]string{"field": "runAsUser"}}}}}
	rootMembers := "/servers/survival/access/members"
	preview(rootMembers, securityReader)
	call(second, admin, "POST", rootMembers, securityReader, 204)
	count(1)
	call(first, responder, "PUT", rootPath, map[string]bool{"allowRootOverrides": false}, 200)
	call(first, responder, "PUT", rootPath, map[string]bool{"allowRootOverrides": true}, 403)
	call(second, responder, "GET", rootPath+"?cluster=other", nil, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE role_permissions SET permission=? WHERE role_name='root-responder' AND permission=?", "security:rootOverrides:enable", "security:rootOverrides:disable"); err != nil {
		t.Fatal(err)
	}
	call(second, responder, "PUT", rootPath, map[string]bool{"allowRootOverrides": true}, 200)
	call(first, responder, "PUT", rootPath, map[string]bool{"allowRootOverrides": false}, 403)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='root-responder' AND permission='security:rootOverrides:read'"); err != nil {
		t.Fatal(err)
	}
	call(second, responder, "GET", rootPath, nil, 403)
	call(first, responder, "PUT", rootPath, map[string]bool{"allowRootOverrides": true}, 403)
	role := roles + "/match-observer"
	call(first, reader, "GET", roles, nil, 403)
	checkDeletable := func(id string, want bool) {
		t.Helper()
		var library struct {
			Roles []struct {
				ID        string
				Deletable *bool
			}
		}
		if err := json.Unmarshal([]byte(call(first, admin, "GET", roles, nil, 200)), &library); err != nil {
			t.Fatal(err)
		}
		for _, r := range library.Roles {
			if r.ID != id {
				continue
			}
			if r.Deletable == nil || *r.Deletable != want {
				t.Fatalf("%s deletion capability missing or different from %t", id, want)
			}
			return
		}
		t.Fatalf("server role %s missing", id)
	}
	for _, id := range []string{"viewer", "power-user", "operator", "administrator"} {
		checkDeletable(id, false)
		for _, op := range []string{"retire", "delete"} {
			mutation := map[string]string{"operation": op}
			call(first, admin, "POST", roles+"/"+id+"/preview", mutation, 400)
			call(second, admin, "PUT", roles+"/"+id, mutation, 400)
		}
	}
	grant := func(action string) map[string]string { return map[string]string{"action": action} }
	create := map[string]any{"operation": "create", "name": "Match observer", "grants": []any{grant("server.view")}}
	call(first, admin, "PUT", role, create, 409)
	preview(role, create)
	call(second, admin, "PUT", role, create, 200)
	checkDeletable("match-observer", true)
	call(first, admin, "POST", role+"/preview", create, 409)
	members := "/servers/survival/access/members"
	invite := map[string]any{"operation": "invite", "userId": reader.id, "roleIds": []string{"match-observer"}}
	call(first, admin, "POST", members+"/preview", map[string]any{"operation": "invite", "userId": reader.id}, 400)
	preview(members, invite)
	// A controller heartbeat does not change the assignment under review.
	live, err := k.GetServer(ctx, ns, "survival")
	if err != nil {
		t.Fatal(err)
	}
	live.SetResourceVersion("7")
	live.Object["status"] = map[string]any{"phase": "Running"}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).UpdateStatus(ctx, live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	call(second, admin, "POST", members, invite, 204)
	checkDeletable("match-observer", false)
	call(first, reader, "GET", "/servers/survival", nil, 200)
	call(second, reader, "POST", "/servers/survival:restart", nil, 403)
	edit := map[string]any{"operation": "edit", "name": "Match observer", "grants": []any{grant("server.view"), grant("power.restart")}}
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", reader.id); err != nil {
		t.Fatal(err)
	}
	var dormant struct{ Impact roleImpact }
	diff := preview(role, edit)
	if err := json.Unmarshal([]byte(diff), &dormant); err != nil || len(dormant.Impact.Targets) != 1 ||
		!dormant.Impact.Targets[0].Suspended || dormant.Impact.Targets[0].UserID != reader.id ||
		dormant.Impact.CoveredAssignees.Count == nil || *dormant.Impact.CoveredAssignees.Count != 1 || !strings.Contains(diff, "power.restart") {
		t.Fatalf("missing dormant role change: %s (%v)", diff, err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=0 WHERE id=?", reader.id); err != nil {
		t.Fatal(err)
	}
	call(second, admin, "PUT", role, edit, 409)
	if diff := preview(role, edit); !strings.Contains(diff, "uid-a") || !strings.Contains(diff, "power.restart") || strings.Contains(diff, "uid-b") {
		t.Fatalf("unexpected impact %s", diff)
	}
	block := "/access/blocks/owner-hidden"
	rule := map[string]any{"operation": "create", "rule": map[string]any{"subjectUser": owner.id, "action": "server.view", "cluster": "local", "namespace": ns, "server": "survival"}}
	call(first, owner, "POST", block+"/preview", rule, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=?", owner.id); err != nil {
		t.Fatal(err)
	}
	var dormantBlock struct{ Impact blockImpact }
	diff = preview(block, rule)
	if err := json.Unmarshal([]byte(diff), &dormantBlock); err != nil || len(dormantBlock.Impact.Targets) != 1 ||
		!dormantBlock.Impact.Targets[0].Suspended || dormantBlock.Impact.Targets[0].RegistrationUID != "cluster" ||
		dormantBlock.Impact.Targets[0].UserID != owner.id || dormantBlock.Impact.Targets[0].UID != "uid-a" {
		t.Fatalf("missing dormant Block change: %s (%v)", diff, err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET suspended=0 WHERE id=?", owner.id); err != nil {
		t.Fatal(err)
	}
	call(second, admin, "PUT", block, rule, 409)
	if diff := preview(block, rule); !strings.Contains(diff, "uid-a") {
		t.Fatalf("Block omitted the target: %s", diff)
	}
	call(second, admin, "PUT", block, rule, 204)
	call(first, admin, "PUT", role, edit, 409)
	for _, op := range [][2]string{{"POST", ":transfer"}, {"POST", ":wipe-data"}, {"DELETE", ""}} {
		call(second, owner, op[0], "/servers/survival"+op[1], nil, 404)
	}
	call(second, owner, "GET", "/servers/staging", nil, 200)
	call(first, reader, "GET", "/servers/survival", nil, 200)
	preview(role, edit)
	call(first, admin, "PUT", role, edit, 200)
	call(second, reader, "POST", "/servers/survival:restart", nil, 202)
	readOnly := map[string]any{"operation": "edit", "name": "Match observer", "grants": []any{grant("server.view")}}
	preview(role, readOnly)
	call(second, admin, "PUT", role, readOnly, 200)
	call(first, reader, "POST", "/servers/survival:restart", nil, 403)
	call(first, reader, "GET", "/servers/survival", nil, 200)
	preview(role, edit)
	call(first, admin, "PUT", role, edit, 200)
	// The same reader has one direct assignment and one inherited assignment.
	// Retirement keeps the current role effective on both servers.
	seedRole(t, store, "retire-coverage")
	execCoverage := func(statement string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	execCoverage("INSERT INTO workload_role_scopes(role_name,cluster,namespace,registration_uid,namespace_uid) VALUES ('retire-coverage','local',?,'cluster','ns')", ns)
	execCoverage("INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES ('retire-coverage','match-observer')")
	execCoverage("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES (?,'retire-coverage','local',?,'workload','cluster','ns')", reader.id, ns)
	// Staging has no direct membership to conceal a broken inheritance
	// path. Edit while both replicas lack inventory, then reuse the same
	// reader session as soon as the cluster is available again.
	call(second, reader, "POST", "/servers/staging:restart", nil, 202)
	reg.Set("local", unavailableFleetClient())
	var outage struct{ Impact roleImpact }
	diff = preview(role, readOnly)
	if err := json.Unmarshal([]byte(diff), &outage); err != nil || !outage.Impact.Partial ||
		outage.Impact.CoveredServers.State != "unknown" || outage.Impact.CoveredServers.Count != nil ||
		!outage.Impact.Future || outage.Impact.DirectAssignments != 1 {
		t.Fatalf("lost assignment or reported exact coverage during outage: %s (%v)", diff, err)
	}
	call(second, admin, "PUT", role, readOnly, 200)
	reg.Set("local", k)
	call(first, reader, "POST", "/servers/staging:restart", nil, 403)
	call(second, reader, "POST", "/servers/survival:restart", nil, 403)
	call(first, reader, "GET", "/servers/staging", nil, 200)
	preview(role, edit)
	call(first, admin, "PUT", role, edit, 200)
	call(second, reader, "POST", "/servers/staging:restart", nil, 202)
	retire := map[string]any{"operation": "retire"}
	var coverage struct{ Impact roleImpact }
	raw := preview(role, retire)
	if err := json.Unmarshal([]byte(raw), &coverage); err != nil {
		t.Fatal(err)
	}
	impact := coverage.Impact
	if impact.DirectAssignments != 1 || impact.CoveredServers.Count == nil || *impact.CoveredServers.Count != 2 ||
		impact.CoveredAssignees.Count == nil || *impact.CoveredAssignees.Count != 1 || !impact.Future || len(impact.Targets) != 0 {
		t.Fatalf("retirement coverage: %s", raw)
	}
	for _, incomplete := range []bool{true, false} {
		absent, err := roleDecisionImpact(ctx, store.DB, impact.ServerRoleImpact, nil, incomplete)
		if err != nil || absent.DirectAssignments != 1 || incomplete && (absent.CoveredServers.State != "unknown" || absent.CoveredServers.Count != nil) ||
			!incomplete && (absent.CoveredServers.State != "exact" || absent.CoveredServers.Count == nil || *absent.CoveredServers.Count != 0) {
			t.Fatalf("incomplete=%t impact=%+v err=%v", incomplete, absent, err)
		}
	}
	call(first, admin, "PUT", role, retire, 200)
	call(second, reader, "POST", "/servers/survival:restart", nil, 202)
	call(first, reader, "POST", "/servers/staging:restart", nil, 202)
	future := fleetObject("GameServer", ns, "late-match", "uid-late")
	future.SetResourceVersion("8")
	future.Object["spec"] = map[string]any{}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(ctx, future, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	call(second, reader, "POST", "/servers/late-match:restart", nil, 202)
	// SQLite runs with foreign keys disabled. Remove the synthetic scope
	// definition and its inheritance exactly as the workload-role writer does.
	execCoverage("DELETE FROM user_role_bindings WHERE role_name='retire-coverage'")
	execCoverage("DELETE FROM workload_role_inheritance WHERE role_name='retire-coverage'")
	execCoverage("DELETE FROM workload_role_scopes WHERE role_name='retire-coverage'")
	execCoverage("DELETE FROM roles WHERE name='retire-coverage'")
	call(first, reader, "GET", "/servers/late-match", nil, 404)
	call(second, reader, "GET", "/servers/staging", nil, 404)
	call(first, reader, "GET", "/servers/survival", nil, 200)
	assertReferences := func(wantDirect int) {
		t.Helper()
		var direct, inherited int
		if err := store.DB.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM server_access_member_roles WHERE role_id=?),
			(SELECT COUNT(*) FROM workload_role_inheritance WHERE server_role_id=?)`, "match-observer", "match-observer").Scan(&direct, &inherited); err != nil || direct != wantDirect || inherited != 0 {
			t.Fatalf("role references: direct=%d want=%d inherited=%d want=0 err=%v", direct, wantDirect, inherited, err)
		}
	}
	assertReferences(1)
	call(first, admin, "POST", role+"/preview", map[string]string{"operation": "delete"}, 409)
	call(first, admin, "POST", "/servers/staging/access/members/preview", invite, 400)
	remove := map[string]any{"operation": "remove", "userId": reader.id}
	preview(members, remove)
	call(second, admin, "DELETE", fmt.Sprintf("%s/%d", members, reader.id), remove, 204)
	call(first, reader, "GET", "/servers/survival", nil, 404)
	assertReferences(0)
	drop := map[string]any{"operation": "delete"}
	for _, ref := range []struct{ insert, remove string }{
		{`INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES('explicit-only','match-observer')`, "DELETE FROM workload_role_inheritance WHERE server_role_id='match-observer'"},
		{`INSERT INTO access_blocks(id,subject_role,cluster,registration_uid,namespace,namespace_uid,action,selectors)
			VALUES('stale-block','match-observer','offline','prior','gameplane-games','ns','server.view','[]')`, "DELETE FROM access_blocks WHERE id='stale-block'"},
		{`INSERT INTO access_template_role_permissions(role_id,template_identity,permission_id) VALUES('match-observer','game','operation')`, "DELETE FROM access_template_role_permissions WHERE role_id='match-observer'"},
		{`INSERT INTO access_template_contributions(base_id,template_identity,permission_id,source) VALUES('match-observer','game','operation','declared')`, "DELETE FROM access_template_contributions WHERE base_id='match-observer'"},
	} {
		execCoverage(ref.insert)
		checkDeletable("match-observer", false)
		call(first, admin, "POST", role+"/preview", drop, 409)
		execCoverage(ref.remove)
		checkDeletable("match-observer", true)
	}
	preview(role, drop)
	call(first, admin, "PUT", role, drop, 200)
	call(first, admin, "POST", role+"/preview", create, 409)
	lift := map[string]any{"operation": "remove"}
	preview(block, lift)
	call(second, admin, "PUT", block, lift, 204)
	call(first, owner, "GET", "/servers/survival", nil, 200)
}

func TestBlockActionsRequireVerifiedGenerations(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	admin := bindingTestAdmin(t, store)
	member := seedUser(t, store, "block-subject", assignedServersOnly, "")
	pgBind(t, store, member, assignedServersOnly)
	sessions := auth.NewSessionStore(store)
	session, csrf, err := sessions.Create(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	ordinary, _, err := sessions.Create(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	const ns = scope.DefaultNamespace
	k := reg.Default()
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	server := fleetObject("GameServer", ns, "arena", "server-live")
	if _, err := servers.Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	app := chi.NewRouter()
	app.Use(sessions.Authenticate)
	app.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	MountAccessBlocks(app, store, audit.New(store))
	call := func(cookie, method, path string, body any, want int) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, method, "/access/blocks"+path, bytes.NewReader(data))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.Bytes()
	}
	call(ordinary, "GET", "", nil, 403)
	commit := func(path string, operation string, rule *access.BlockRule) {
		t.Helper()
		body := blockRequest{Rule: rule, Operation: operation}
		raw := call(session, "POST", path+"/preview", body, 200)
		var receipt struct{ Preview string }
		if err := json.Unmarshal(raw, &receipt); err != nil || receipt.Preview == "" {
			t.Fatalf("preview %s: %v", raw, err)
		}
		body.Preview = receipt.Preview
		call(session, "PUT", path, body, 204)
	}
	rule := access.BlockRule{SubjectUser: member, Cluster: "local", Namespace: ns, Server: "arena", Action: "server.view"}
	for _, tc := range []struct {
		alter func(*access.BlockRule)
		want  int
	}{
		{func(v *access.BlockRule) { v.ID = "other" }, 400},
		{func(v *access.BlockRule) { v.RegistrationUID = "old" }, 409},
		{func(v *access.BlockRule) { v.NamespaceUID = "old" }, 409},
		{func(v *access.BlockRule) { v.ServerUID = "old" }, 409},
	} {
		stale := rule
		tc.alter(&stale)
		body := blockRequest{Rule: &stale, Operation: "create"}
		call(session, "POST", "/one/preview", body, tc.want)
		call(session, "PUT", "/one", body, tc.want)
	}
	commit("/one", "create", &rule)
	namespace := rule
	namespace.Server = ""
	commit("/whole", "create", &namespace)
	check := func(id string, edit, rebind bool) {
		t.Helper()
		var list []struct {
			access.BlockRule
			Editable   *bool
			Rebindable *bool
		}
		if err := json.Unmarshal(call(session, "GET", "", nil, 200), &list); err != nil {
			t.Fatal(err)
		}
		for _, item := range list {
			if item.ID != id {
				continue
			}
			if item.Editable == nil || *item.Editable != edit || item.Rebindable == nil || *item.Rebindable != rebind {
				t.Fatalf("wrong edit or rebind for %s, want %v %v", id, edit, rebind)
			}
			return
		}
		t.Fatalf("missing Block %s", id)
	}
	check("one", true, false)
	check("whole", true, false)
	prior := rule
	prior.RegistrationUID, prior.NamespaceUID, prior.ServerUID = "local-generation", "uid-"+ns, "server-live"
	conflict := func(op string, changed access.BlockRule) {
		t.Helper()
		body := blockRequest{Operation: op, Rule: &changed}
		call(session, "POST", "/one/preview", body, 409)
		call(session, "PUT", "/one", body, 409)
	}
	for _, op := range []string{"edit", "rebind"} {
		wrong := prior
		wrong.ServerUID = "unrelated"
		conflict(op, wrong)
		wrong = prior
		wrong.RegistrationUID = "unrelated"
		conflict(op, wrong)
		wrong = prior
		wrong.NamespaceUID = "unrelated"
		conflict(op, wrong)
	}
	commit("/one", "edit", &prior)
	if err := servers.Delete(ctx, "arena", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	check("one", false, false)
	server.SetUID("server-replacement")
	if _, err := servers.Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("one", false, true)
	check("whole", true, false)
	call(session, "POST", "/one/preview", blockRequest{Operation: "edit", Rule: &rule}, 409)
	commit("/one", "rebind", &prior)
	check("one", true, false)
	namespaces := k.Typed.CoreV1().Namespaces()
	live, err := namespaces.Get(ctx, ns, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	live.UID = "ns-replacement"
	if _, err := namespaces.Update(ctx, live, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	server.SetUID("ns-restore")
	if _, err := servers.Update(ctx, server, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check("one", false, true)
	check("whole", false, true)
	// Combining the old namespace with the new server is never a generation.
	replacement := prior
	replacement.ServerUID = "ns-restore"
	conflict("rebind", replacement)
	replacement.NamespaceUID = "ns-replacement"
	commit("/one", "rebind", &replacement)
	check("one", true, false)
	commit("/whole", "rebind", &namespace)
	check("whole", true, false)
	if err := namespaces.Delete(ctx, ns, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	check("whole", false, false)
	check("one", false, false)
	commit("/one", "remove", nil)
	commit("/whole", "remove", nil)
	if raw := call(session, "GET", "", nil, 200); strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("offline removal left rules: %s", raw)
	}
}
