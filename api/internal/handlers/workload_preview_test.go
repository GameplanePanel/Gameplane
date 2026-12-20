package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Exercise shared and template-only inheritance through both scope editors.
// A second cluster uses the same namespace and must never appear in coverage.
func TestScopePreviewMatchesCurrentAndFutureWorkloads(t *testing.T) {
	scopePreviewCases(t, newTestStore(t))
}

func scopePreviewCases(t *testing.T, store *db.Store) {
	t.Helper()
	reg := bindingTestRegistry()
	home, _ := reg.Get("local")
	remote, _ := reg.Get("remote")
	ns := scope.DefaultNamespace
	createServer := func(client *kube.Client, name, uid, template string) {
		t.Helper()
		obj := fleetObject("GameServer", ns, name, uid)
		obj.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": template}}
		if _, err := client.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"cs2", "valheim"} {
		obj := fleetObject("GameTemplate", "", name, "installed-"+name)
		obj.Object["spec"] = map[string]any{"image": name + ":test", "serverAccess": map[string]any{
			"permissions": []any{map[string]any{"id": "see", "action": "server.view"}},
			"roles":       []any{map[string]any{"id": "referee", "displayName": "Match referee", "permissions": []any{"see"}}},
		}}
		if _, err := remote.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	createServer(home, "another", "outside", "cs2")
	rt := &access.Runtime{Registry: reg, Store: store}
	candidate, err := rt.ReviewCandidate(t.Context(), "remote", ns, "cs2", "")
	if err != nil {
		t.Fatal(err)
	}
	prior, err := access.ReadPublication(t.Context(), store.DB, candidate.Identity)
	if err != nil {
		t.Fatal(err)
	}
	published, err := prior.Propose(candidate, access.PublicationChange{Operation: "approve"}, 2)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := store.BeginUserManagement(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := access.SavePublication(t.Context(), tx, published); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	referee := sa.TemplateRoleID(candidate.Identity, "referee")
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_roles(id,name,grants) VALUES('observer','Match observer','[{"action":"server.view"}]')`); err != nil {
		t.Fatal(err)
	}
	person := seedUser(t, store, "person", "@assigned-servers-only", "")
	actorID := bindingTestAdmin(t, store)
	routes, _ := bindingTestRouter(t, store, actorID, reg)
	routes = audit.Middleware(audit.New(store))(routes)
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		routes.ServeHTTP(w, r.WithContext(access.WithRuntime(r.Context(), rt)))
	})
	query := "?cluster=remote&namespace=" + ns
	created := commitScopeRole(t, router, "create", "match-staff", query, map[string]any{"serverRoleIds": []string{"observer", referee}})
	if !created.Future || created.Partial || len(created.Coverage) != 0 || created.Assignments != 0 {
		t.Fatalf("invalid empty inventory: %+v", created)
	}
	checkCount := func(c scopeCount, n int) {
		t.Helper()
		if c.State != "exact" || c.Count == nil || *c.Count != n {
			t.Fatalf("count %+v, want %d exact", c, n)
		}
	}
	checkCount(created.Counts.Servers, 0)
	checkCount(created.Counts.After.Matches, 0)
	createServer(remote, "a", "cs2-a", "cs2")
	createServer(remote, "b", "valheim-b", "valheim")
	path := "/users/" + strconv.FormatInt(person, 10) + "/bindings"
	body := addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "match-staff"}
	preview := func() bindingChange {
		t.Helper()
		res := rawBindingRequest(t, router, "POST", path+"/preview", body)
		var p bindingChange
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &p) != nil || p.Preview == "" {
			t.Fatalf("binding preview: %d %s", res.Code, res.Body)
		}
		return p
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", person); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,targets,primary_role)
		VALUES(?,?,'','','','',0,'[]','@assigned-servers-only')`, person, actorID); err != nil {
		t.Fatal(err)
	}
	dormant := preview()
	checkCount(dormant.Counts.NewlyVisible, 0)
	if len(dormant.Targets) != 2 {
		t.Fatalf("dormant recipient missing from review: %+v", dormant)
	}
	for _, target := range dormant.Targets {
		if target.UserID != person || !target.Suspended || !target.PendingSetup || !slices.ContainsFunc(target.Decisions, func(change access.Change) bool {
			return change.After.Request.Action == "server.view" && change.After.Status == access.Permitted && change.Before.Status == access.Denied
		}) {
			t.Fatalf("incorrect reactivation projection: %+v", target)
		}
	}
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM member_account_invitations WHERE user_id=?", person); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", person); err != nil {
		t.Fatal(err)
	}
	body.Preview = dormant.Preview
	if res := rawBindingRequest(t, router, "POST", path, body); res.Code != http.StatusConflict {
		t.Fatalf("reactivated recipient accepted stale preview: %d %s", res.Code, res.Body)
	}
	body.Preview = ""
	p := preview()
	unreachable := true
	remote.Typed.(*kubefake.Clientset).PrependReactor("get", "namespaces", func(_ ktesting.Action) (bool, runtime.Object, error) {
		if unreachable {
			return true, nil, apierrors.NewServiceUnavailable("private transport detail")
		}
		return false, nil, nil
	})
	unverified := rawBindingRequest(t, router, "POST", path+"/preview", body)
	var unavailable struct {
		Counts  struct{ Servers scopeCount }
		Preview string
	}
	if unverified.Code != 503 || json.Unmarshal(unverified.Body.Bytes(), &unavailable) != nil || unavailable.Counts.Servers.State != "unknown" || unavailable.Counts.Servers.Count != nil || unavailable.Preview != "" || strings.Contains(unverified.Body.String(), "private transport detail") {
		t.Fatalf("unverified workload: %d %s", unverified.Code, unverified.Body)
	}
	unreachable = false
	offline := true
	remote.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(_ ktesting.Action) (bool, runtime.Object, error) {
		if offline {
			return true, nil, errors.New("inventory unavailable")
		}
		return false, nil, nil
	})
	unknown := preview()
	if !unknown.Partial || unknown.Counts.Servers.State != "unknown" || unknown.Counts.Servers.Count != nil || unknown.Counts.After.Matches.State != "unknown" || len(unknown.Coverage) != 0 {
		t.Fatalf("unavailable inventory disclosed as a verified count: %+v", unknown)
	}
	for _, role := range unknown.Counts.After.Roles {
		if role.Matches.State != "unknown" || role.Matches.Count != nil {
			t.Fatal(role)
		}
	}
	// Even with no visible inventory, the confirmation pins its subject.
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET role_source='sso' WHERE id=?", person); err != nil {
		t.Fatal(err)
	}
	body.Preview = unknown.Preview
	if res := rawBindingRequest(t, router, "POST", path, body); res.Code != http.StatusConflict {
		t.Fatalf("changed primary source accepted stale preview: %d %s", res.Code, res.Body)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET role_source='manual' WHERE id=?", person); err != nil {
		t.Fatal(err)
	}
	offline = false
	if p.Partial || len(p.Coverage) != 2 || len(p.Targets) != 2 {
		t.Fatalf("initial scope coverage: %+v", p)
	}
	checkCount(p.Counts.Servers, 2)
	checkCount(p.Counts.After.Matches, 2)
	checkCount(p.Counts.NewlyVisible, 2)
	if len(p.Counts.After.Roles) != 2 || len(p.Counts.After.Templates) != 2 {
		t.Fatalf("missing role/template totals: %+v", p.Counts)
	}
	for _, role := range p.Counts.After.Roles {
		if role.ID == referee {
			checkCount(role.Matches, 1)
			if role.Template != candidate.Identity || len(role.Templates) != 1 {
				t.Fatal(role)
			}
		} else {
			checkCount(role.Matches, 2)
			if len(role.Templates) != 2 {
				t.Fatal(role)
			}
		}
	}
	for _, c := range p.Coverage {
		if c.Cluster != "remote" || c.Namespace != ns || !slices.Contains(c.AfterRoles, "observer") || slices.Contains(c.AfterRoles, referee) != (c.UID == "cs2-a") {
			t.Fatalf("wrong role match: %+v", c)
		}
	}
	body.Preview = p.Preview
	worlds := remote.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	changeTemplate := func(name string) {
		t.Helper()
		obj, err := worlds.Get(t.Context(), "b", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		obj.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": name}}
		if _, err = worlds.Update(t.Context(), obj, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	changeTemplate("cs2")
	if res := rawBindingRequest(t, router, "POST", path, body); res.Code != 409 {
		t.Fatalf("changed effective template accepted: %d %s", res.Code, res.Body)
	}
	changeTemplate("valheim")
	checkBindings := func(want int) {
		t.Helper()
		var active int
		if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM user_role_bindings WHERE user_id=? AND binding_kind='workload'", person).Scan(&active); err != nil || active != want {
			t.Fatalf("workload bindings: got %d, want %d (%v)", active, want, err)
		}
	}
	checkBindings(0)
	createServer(remote, "c", "cs2-c", "cs2")
	if res := rawBindingRequest(t, router, "POST", path, body); res.Code != 201 {
		t.Fatalf("future match invalidated the reviewed inheritance rule: %d %s", res.Code, res.Body)
	}
	// Compare the committed sources with the preview. A uniform role can
	// otherwise conceal a missing referee grant on both CS2 matches.
	checkSources := func(cluster, name string, want ...string) {
		t.Helper()
		ctx := auth.WithUser(t.Context(), &auth.User{ID: person})
		server, err := rt.Resolve(ctx, cluster, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := access.Load(ctx, store, person, server.Target)
		if err != nil {
			t.Fatal(err)
		}
		d := snapshot.Decide(access.Request{Action: "server.view", Operation: access.Projection("server.view")}, server.Gates(ctx))
		var got []string
		for _, grant := range d.Grants {
			got = append(got, grant.Kind)
		}
		slices.Sort(got)
		status := access.Permitted
		if len(want) == 0 {
			status = access.Denied
		}
		if d.Status != status || !slices.Equal(got, want) {
			t.Fatalf("%s/%s sources: got %+v, want %s %v", cluster, name, d, status, want)
		}
	}
	checkBindings(1)
	checkSources("remote", "a", "inherited-role", "template-role")
	checkSources("remote", "b", "inherited-role")
	checkSources("remote", "c", "inherited-role", "template-role")
	checkSources("local", "another")
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES(?,'remote',?,'b','remote-generation',?,'valheim-b','[{"action":"server.view"}]')`, person, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	edited := commitScopeRole(t, router, "edit", "match-staff", query, map[string]any{"serverRoleIds": []string{referee}})
	if edited.Assignments != 1 || len(edited.Coverage) != 3 {
		t.Fatalf("role edit counted servers as bindings: %+v", edited)
	}
	checkView := func(uid, after string, changes []policyTarget) {
		t.Helper()
		for _, target := range changes {
			if target.UID != uid || target.UserID != person {
				continue
			}
			for _, d := range target.Decisions {
				if d.After.Request.Action == "server.view" && d.Before.Status == access.Permitted && d.After.Status == after {
					return
				}
			}
		}
		t.Fatalf("missing effective view change on %s to %s", uid, after)
	}
	checkView("valheim-b", access.Permitted, edited.Targets)
	checkCount(edited.Counts.After.Matches, 2)
	checkCount(edited.Counts.NewlyVisible, 0)
	checkCount(edited.Counts.LosingVisibility, 0)
	for _, c := range edited.Coverage {
		if len(c.AfterRoles) != 0 && c.UID == "valheim-b" || (c.UID != "valheim-b" && !slices.Equal(c.AfterRoles, []string{referee})) {
			t.Fatalf("sole template match: %+v", c)
		}
	}
	createServer(remote, "d", "valheim-d", "valheim")
	checkSources("remote", "d")
	changeTemplate("cs2")
	checkSources("remote", "b", "direct-grant", "template-role")
	changeTemplate("valheim")
	checkSources("remote", "b", "direct-grant")
	checkSources("remote", "c", "template-role")
	checkBindings(1)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=1 WHERE id=?", person); err != nil {
		t.Fatal(err)
	}
	clearInheritance := map[string]any{"operation": "edit", "name": "match-staff", "serverRoleIds": []string{}}
	opt := rawBindingRequest(t, router, "POST", "/scope-roles/preview"+query, clearInheritance)
	var paused scopeRoleChange
	if opt.Code != http.StatusOK || json.Unmarshal(opt.Body.Bytes(), &paused) != nil || len(paused.Targets) != 2 {
		t.Fatalf("suspended template-only assignment missing from role edit: %d %s", opt.Code, opt.Body)
	}
	if paused.Assignments != 1 || len(paused.Assignees) != 1 || paused.Assignees[0].UserID != person || paused.Assignees[0].Scope != paused.Scope ||
		paused.Scope.Cluster != "remote" || paused.Scope.RegistrationUID != "remote-generation" || paused.Scope.Namespace != ns || paused.Scope.NamespaceUID != "uid-"+ns {
		t.Fatalf("preview did not identify the affected account and exact scope: %+v", paused.Assignees)
	}
	for _, target := range paused.Targets {
		if !target.Suspended || target.PendingSetup {
			t.Fatal("wrong dormant assignee state", target)
		}
	}
	checkView("cs2-a", access.Denied, paused.Targets)
	checkView("cs2-c", access.Denied, paused.Targets)
	checkCount(paused.Counts.LosingVisibility, 0)
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET suspended=0 WHERE id=?", person); err != nil {
		t.Fatal(err)
	}
	clearInheritance["preview"] = paused.Preview
	if res := rawBindingRequest(t, router, "PUT", "/scope-roles/match-staff"+query, clearInheritance); res.Code != http.StatusConflict {
		t.Fatalf("reactivated assignment allowed stale role edit: %d %s", res.Code, res.Body)
	}
	cleared := commitScopeRole(t, router, "edit", "match-staff", query, map[string]any{"serverRoleIds": []string{}})
	if !cleared.Future || cleared.Assignments != 1 {
		t.Fatal("clearing optional roles changed the stored assignment")
	}
	checkView("cs2-a", access.Denied, cleared.Targets)
	checkView("cs2-c", access.Denied, cleared.Targets)
	checkCount(cleared.Counts.After.Matches, 0)
	checkCount(cleared.Counts.LosingVisibility, 2)
	createServer(remote, "e", "cs2-e", "cs2")
	for _, name := range []string{"a", "c", "d", "e"} {
		checkSources("remote", name)
	}
	checkSources("remote", "b", "direct-grant")
	checkBindings(1)

	// One authoritative event for the assignment and each live edit.
	readEvents := func(method, route string, count int) map[string][]policyTarget {
		t.Helper()
		rows, err := store.DB.QueryContext(t.Context(), `SELECT e.actor,e.reason,s.registration_uid,s.namespace_uid
			FROM audit_events e LEFT JOIN audit_scope_targets s ON s.event_id=e.id
			WHERE e.method=? AND e.path=? AND e.status BETWEEN 200 AND 299 ORDER BY e.id`, method, route)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rows.Close() }()
		found := map[string][]policyTarget{}
		for rows.Next() {
			var actor, raw, regUID, nsUID string
			var record struct {
				ActorID       int64          `json:"actorId"`
				SubjectID     int64          `json:"subjectId"`
				OperationID   string         `json:"operationId"`
				Targets       []policyTarget `json:"targets"`
				Before, After *workloadRole
			}
			if err := rows.Scan(&actor, &raw, &regUID, &nsUID); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(raw), &record); err != nil {
				t.Fatal(err)
			}
			if actor != "workload-test-admin" || record.ActorID != actorID || regUID != "remote-generation" || nsUID != "uid-"+ns ||
				record.OperationID == "" || record.After == nil || record.After.Name != "match-staff" {
				t.Fatalf("incorrect audit provenance: %s", raw)
			}
			if method == "POST" && (record.SubjectID != person || len(record.After.ServerRoles) != 2) ||
				method == "PUT" && record.Before == nil {
				t.Fatalf("missing assignment delta: %s", raw)
			}
			if _, duplicate := found[record.OperationID]; duplicate {
				t.Fatal("duplicate operation ID")
			}
			found[record.OperationID] = record.Targets
		}
		if err := rows.Err(); err != nil || len(found) != count {
			t.Fatalf("audit rows=%d want=%d err=%v", len(found), count, err)
		}
		return found
	}
	if targets := readEvents("POST", path, 1)[body.Preview]; len(targets) != 3 {
		t.Fatalf("binding event covers %d UIDs", len(targets))
	}
	recorded := readEvents("PUT", "/scope-roles/match-staff", 2)
	checkView("valheim-b", access.Permitted, recorded[edited.Preview])
	checkView("cs2-a", access.Denied, recorded[cleared.Preview])
	checkView("cs2-c", access.Denied, recorded[cleared.Preview])
	res := rawBindingRequest(t, router, "GET", "/scope-audit"+query, nil)
	var page struct{ Total int }
	if json.Unmarshal(res.Body.Bytes(), &page) != nil || res.Code != 200 || page.Total != 4 ||
		strings.Contains(res.Body.String(), "operationId") || strings.Contains(res.Body.String(), referee) || strings.Contains(res.Body.String(), "cs2-a") {
		t.Fatalf("scoped audit projection: %d %s", res.Code, res.Body)
	}
}
