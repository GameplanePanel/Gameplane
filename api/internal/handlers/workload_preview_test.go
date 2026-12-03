package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Exercise shared and template-only inheritance through both scope editors.
// A second cluster uses the same namespace and must never appear in coverage.
func TestScopePreviewMatchesCurrentAndFutureWorkloads(t *testing.T) {
	store := newTestStore(t)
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
	p := preview()
	if p.Partial || len(p.Coverage) != 2 || len(p.Targets) != 2 {
		t.Fatalf("initial scope coverage: %+v", p)
	}
	for _, c := range p.Coverage {
		if c.Cluster != "remote" || c.Namespace != ns || !slices.Contains(c.AfterRoles, "observer") || slices.Contains(c.AfterRoles, referee) != (c.UID == "cs2-a") {
			t.Fatalf("wrong role match: %+v", c)
		}
	}
	body.Preview = p.Preview
	createServer(remote, "c", "cs2-c", "cs2")
	if res := rawBindingRequest(t, router, "POST", path, body); res.Code != 409 {
		t.Fatalf("accepted stale inventory: %d %s", res.Code, res.Body)
	}
	body.Preview = preview().Preview
	if res := rawBindingRequest(t, router, "POST", path, body); res.Code != 201 {
		t.Fatalf("assignment: %d %s", res.Code, res.Body)
	}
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
	for _, c := range edited.Coverage {
		if len(c.AfterRoles) != 0 && c.UID == "valheim-b" || (c.UID != "valheim-b" && !slices.Equal(c.AfterRoles, []string{referee})) {
			t.Fatalf("sole template match: %+v", c)
		}
	}
	cleared := commitScopeRole(t, router, "edit", "match-staff", query, map[string]any{"serverRoleIds": []string{}})
	if !cleared.Future || cleared.Assignments != 1 {
		t.Fatal("clearing optional roles changed the stored assignment")
	}
	checkView("cs2-a", access.Denied, cleared.Targets)
	checkView("cs2-c", access.Denied, cleared.Targets)

	// One authoritative event for the assignment and each live edit. The
	// stale confirmation records a 409 and contributes no successful row.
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
