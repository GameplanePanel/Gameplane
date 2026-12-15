package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func reviewPanelIssuance(t *testing.T, h http.Handler, body any) issuanceImpact {
	t.Helper()
	reply := rawBindingRequest(t, h, http.MethodPost, "/roles/permissions/issuance-preview", body)
	var result issuanceImpact
	if reply.Code != 200 || json.Unmarshal(reply.Body.Bytes(), &result) != nil || result.Preview == "" || len(result.Credentials) < 3 {
		t.Fatalf("preview: %d %s", reply.Code, reply.Body)
	}
	return result
}

func TestPanelIssuanceAndRequiredViewsNeedConfirmation(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	for _, tc := range []struct {
		key, name string
		selected  bool
	}{
		{"cluster:joinNode", "join", true},
		{"cluster:issueKubeconfig", "certificate", true},
		{"cluster:registrations:read", "registrations", true},
		{"sftp:tokens:issue", "sftp-issuer", false},
		{"sftp:tokens:read", "sftp-reader", false},
		{"cluster:manage", "legacy-manager", false},
	} {
		t.Run(tc.key, func(t *testing.T) {
			body := map[string]any{"name": tc.name, "permissions": []string{tc.key}}
			if tc.selected {
				body["selections"] = panelChoiceSet{tc.key: {"local-generation"}}
			}
			save := func(method, path string, candidate any, want int) {
				t.Helper()
				got := rawBindingRequest(t, h, method, path, candidate)
				if got.Code != want {
					t.Fatalf("%s %s: %d want %d: %s", method, path, got.Code, want, got.Body)
				}
			}
			save("POST", "/roles", body, 409)
			if roleHasPermission(t, store, tc.name, tc.key) {
				t.Fatal("unconfirmed role was saved")
			}
			body["operation"] = "create"
			impact := reviewPanelIssuance(t, h, body)
			if tc.key == "cluster:manage" {
				for _, item := range impact.Credentials {
					if !item.After.Broad || !item.After.Selected || !item.After.View {
						t.Fatal("legacy grant understated", item)
					}
				}
			}
			body["issuancePreview"] = impact.Preview
			save("POST", "/roles", body, 201)
			path := "/roles/" + tc.name
			save("PATCH", path, map[string]string{"description": "unrelated description"}, 200)
			if tc.selected {
				// Selections on a PATCH are meaningful only alongside a complete permission set.
				save("PATCH", path, map[string]any{"description": "incomplete", "selections": body["selections"]}, 400)
				save("PATCH", path, map[string]any{"description": "same grants", "selections": body["selections"], "permissions": body["permissions"]}, 200)
			}
			// An older client can keep persisted selectors while changing other keys.
			save("PATCH", path, map[string]any{"permissions": []string{tc.key, "servers:inventory"}}, 200)
			remove := map[string]any{"permissions": []string{"servers:inventory"}}
			save("PATCH", path, remove, 409)
			if !roleHasPermission(t, store, tc.name, tc.key) {
				t.Fatal("unconfirmed removal persisted")
			}
			remove["operation"], remove["name"] = "edit", tc.name
			remove["issuancePreview"] = reviewPanelIssuance(t, h, remove).Preview
			save("PATCH", path, remove, 200)
			if roleHasPermission(t, store, tc.name, tc.key) {
				t.Fatal("confirmed removal had no effect")
			}
		})
	}
}

func TestPanelIssuanceReceiptLifecycle(t *testing.T) {
	panelIssuanceReceiptCases(t, newTestStore(t))
}

func panelIssuanceReceiptCases(t *testing.T, store *db.Store) {
	t.Helper()
	reg := bindingTestRegistry()
	a := bindingTestAdmin(t, store)
	b := seedUser(t, store, "other-reviewer", "admin", "")
	pgBind(t, store, b, "admin")
	h, _ := bindingTestRouter(t, store, a, reg)
	other, _ := bindingTestRouter(t, store, b, reg)
	const view = "cluster:registrations:read"
	const role = "registration-reader"
	choices := panelChoiceSet{view: {"local-generation"}}
	body := map[string]any{"name": role, "operation": "create", "permissions": []string{view}, "selections": choices}
	save := func(handler http.Handler, method, path string, want int) {
		t.Helper()
		w := rawBindingRequest(t, handler, method, path, body)
		if w.Code != want {
			t.Fatalf("%s %s: %d want %d: %s", method, path, w.Code, want, w.Body)
		}
	}
	receipt := reviewPanelIssuance(t, h, body).Preview
	body["issuancePreview"] = receipt
	save(other, "POST", "/roles", 409)
	body["name"] = "different-name"
	save(h, "POST", "/roles", 409)
	body["name"] = role
	body["permissions"] = []string{view, "servers:inventory"}
	save(h, "POST", "/roles", 409)
	body["permissions"] = []string{view}
	choices[view] = []string{"remote-generation"}
	save(h, "POST", "/roles", 409)
	choices[view] = []string{"local-generation"}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE workload_preview_receipts SET expires_at=0 WHERE token=?", receipt); err != nil {
		t.Fatal(err)
	}
	save(h, "POST", "/roles", 409)
	fresh := reviewPanelIssuance(t, h, body).Preview
	if fresh == receipt {
		t.Fatal("expired receipt revived")
	}
	body["issuancePreview"] = fresh
	save(h, "POST", "/roles", 201)
	var count int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM workload_preview_receipts WHERE token=?", fresh).Scan(&count); err != nil || count != 0 {
		t.Fatalf("consumed receipt retained: %d %v", count, err)
	}
	body["operation"] = "edit"
	delete(body, "issuancePreview")
	choices[view] = []string{"remote-generation", "local-generation"}
	save(h, "PATCH", "/roles/"+role, 409)
	body["issuancePreview"] = reviewPanelIssuance(t, h, body).Preview
	// Same members, different order is the same selection.
	choices[view] = []string{"local-generation", "remote-generation"}
	save(h, "PATCH", "/roles/"+role, 200)
	choices[view] = []string{"remote-generation"}
	body["issuancePreview"] = reviewPanelIssuance(t, h, body).Preview
	// An unrelated role-definition change after review cannot be overwritten.
	if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO role_permissions(role_name,permission) VALUES (?, 'servers:inventory')", role); err != nil {
		t.Fatal(err)
	}
	save(h, "PATCH", "/roles/"+role, 409)
	body["issuancePreview"] = reviewPanelIssuance(t, h, body).Preview
	system := reg.Default().Typed.CoreV1().Namespaces()
	ns, err := system.Get(t.Context(), metav1.NamespaceSystem, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ns.UID = "new-local-generation"
	if _, err := system.Update(t.Context(), ns, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	save(h, "PATCH", "/roles/"+role, 409)
}

func TestPanelRoleReviewAndSaveRejectAmbiguousPayloads(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	seedRole(t, store, "existing", "servers:inventory")
	reject := func(method, path, payload string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(payload))
		reply := httptest.NewRecorder()
		h.ServeHTTP(reply, req)
		if reply.Code != 400 {
			t.Errorf("%s %s %s: %d %s", method, path, payload, reply.Code, reply.Body)
		}
	}
	for _, extra := range []string{
		`"unknown":true`, `"PERMISSIONS":[]`, `"issuancePreview":"a","IssuancePreview":"b"`,
		`"name":"changed"`, `"operation":"edit"`, `"selections":{"target":[],"target":[]}`,
	} {
		proposal := `{"operation":"create","name":"another","permissions":[],` + extra + `}`
		reject("POST", "/roles/permissions/issuance-preview", proposal)
		reject("POST", "/roles", proposal)
		reject("PATCH", "/roles/existing", `{"operation":"edit","name":"existing","permissions":[],`+extra+`}`)
	}
	reject("POST", "/roles", `{"name":"extra","permissions":[]}{}`)
	reject("POST", "/roles", `{"operation":"edit","name":"new","permissions":[]}`)
	reject("PATCH", "/roles/existing", `{"operation":"create","permissions":[]}`)
	reject("PATCH", "/roles/existing", `{"name":"different","permissions":[]}`)
	if !roleHasPermission(t, store, "existing", "servers:inventory") {
		t.Fatal("rejected edits changed stored permissions")
	}
}

func TestIssuanceReceiptIsConsumedOnlyWithTheRoleAndAudit(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	body := map[string]any{"name": "panel-issuer", "operation": "create", "permissions": []string{"sftp:tokens:issue"}}
	token := reviewPanelIssuance(t, h, body).Preview
	body["issuancePreview"] = token
	assertReceipt := func(want int) {
		t.Helper()
		var n int
		if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM workload_preview_receipts WHERE token=?", token).Scan(&n); err != nil || n != want {
			t.Fatalf("retained receipts: %d want %d: %v", n, want, err)
		}
	}
	for _, table := range []string{"roles", "audit_events"} {
		// Force storage failures both before and after receipt consumption.
		if _, err := store.DB.ExecContext(t.Context(), "CREATE TRIGGER fail_write BEFORE INSERT ON "+table+" BEGIN SELECT RAISE(ABORT, 'storage unavailable'); END"); err != nil {
			t.Fatal(err)
		}
		if w := rawBindingRequest(t, h, "POST", "/roles", body); w.Code < 500 {
			t.Fatalf("%s write failed, got %d %s", table, w.Code, w.Body)
		}
		assertReceipt(1)
		if roleHasPermission(t, store, "panel-issuer", "sftp:tokens:issue") {
			t.Fatalf("role persisted through %s failure", table)
		}
		if _, err := store.DB.ExecContext(t.Context(), "DROP TRIGGER fail_write"); err != nil {
			t.Fatal(err)
		}
	}
	if w := rawBindingRequest(t, h, "POST", "/roles", body); w.Code != 201 {
		t.Fatalf("retry failed: %d %s", w.Code, w.Body)
	}
	assertReceipt(0)
}

func TestCredentialImpactOfLocalRoleChange(t *testing.T) {
	store := newTestStore(t)
	admin := seedUser(t, store, "credential-review", "admin", "")
	pgBind(t, store, admin, "admin")
	h, _ := bindingTestRouter(t, store, admin, bindingTestRegistry())
	const uid = "local-generation"
	const join = "cluster:joinNode"
	const cert = "cluster:issueKubeconfig"
	const view = "cluster:registrations:read"
	body := map[string]any{"operation": "create", "name": "credential-helper", "permissions": []string{join, view}, "selections": map[string][]string{join: {uid}, view: {uid}}}
	preview := func() issuanceImpact {
		t.Helper()
		r := rawBindingRequest(t, h, http.MethodPost, "/roles/permissions/issuance-preview", body)
		var impact issuanceImpact
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &impact) != nil || impact.Preview == "" || len(impact.Credentials) != 3 {
			t.Fatalf("impact: %d %s", r.Code, r.Body)
		}
		return impact
	}
	first := preview()
	node, kube := first.Credentials[0], first.Credentials[1]
	if node.Scope.RegistrationUID != uid || node.Duty != join || node.Before.Selected || !node.After.Selected || !node.After.View || node.LifetimeHours != 24 || kube.Duty != cert || kube.After.Selected || kube.LifetimeHours != 1 {
		t.Fatalf("initial impact: %+v", first)
	}
	body["issuancePreview"] = first.Preview
	r := rawBindingRequest(t, h, http.MethodPost, "/roles", body)
	if r.Code != 201 {
		t.Fatalf("confirm: %d %s", r.Code, r.Body)
	}
	body["operation"] = "edit"
	body["permissions"] = []string{cert}
	body["selections"] = map[string][]string{cert: {uid}}
	before := preview()
	if !before.Credentials[0].Before.Selected || before.Credentials[0].After.Selected || !before.Credentials[1].After.Selected || before.Credentials[1].After.View {
		t.Fatalf("removal and new grant missing its view: %+v", before)
	}
	body["issuancePreview"] = first.Preview
	r = rawBindingRequest(t, h, http.MethodPatch, "/roles/credential-helper", body)
	if r.Code != 409 {
		t.Fatalf("stale confirmation: %d %s", r.Code, r.Body)
	}
	body["issuancePreview"] = before.Preview
	r = rawBindingRequest(t, h, http.MethodPatch, "/roles/credential-helper", body)
	if r.Code != 200 {
		t.Fatalf("fresh confirmation: %d %s", r.Code, r.Body)
	}
}

func TestScopedServiceTokenImpact(t *testing.T) {
	role := &workloadRole{Permissions: []string{"sftp:tokens:issue", "sftp:tokens:read"}}
	id := scope.WorkloadIdentity{Cluster: "remote", Namespace: "*", RegistrationUID: "registered"}
	before := credentialEffects(id, role, nil, false)
	after := credentialEffects(id, nil, role, false)
	if len(before) != 1 || len(after) != 1 || before[0].Scope != id || before[0].Duty != "sftp:tokens:issue" || !before[0].Before.Selected || before[0].After.Selected || !after[0].After.View {
		t.Fatalf("issuance/revocation impacts: %+v %+v", before, after)
	}
	id.Namespace = "gameplane-games"
	if got := credentialEffects(id, nil, role, false); len(got) != 0 {
		t.Fatalf("namespace conferred cluster trust: %+v", got)
	}
}

func TestPanelIssuanceBindsSharedServiceTokenAssignments(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	h, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	const role = "shared-service"
	const read, issue = "sftp:tokens:read", "sftp:tokens:issue"
	seedRole(t, store, role, read)
	first := seedUser(t, store, "first-holder", assignedServersOnly, "")
	second := seedUser(t, store, "second-holder", assignedServersOnly, "")
	for _, user := range []int64{first, second} {
		pgBind(t, store, user, assignedServersOnly)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id, role_name, cluster, namespace, binding_kind, registration_uid)
		VALUES(?,?,'remote','*','workload','remote-generation')`, first, role); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"name": role, "operation": "edit", "permissions": []string{read, issue}}
	preview := reviewPanelIssuance(t, h, body)
	if len(preview.Credentials) != 4 {
		t.Fatalf("missing shared authority: %+v", preview.Credentials)
	}
	remote := preview.Credentials[3]
	if remote.Scope.Cluster != "remote" || remote.Scope.RegistrationUID != "remote-generation" || remote.Duty != issue ||
		remote.Before.Selected || !remote.Before.View || !remote.After.Selected || !remote.After.View {
		t.Fatalf("remote issue authority: %+v", remote)
	}
	// A panel author lacking remote controls may not use a preview to
	// discover this assignment or approve its changes.
	seedRole(t, store, "panel-only", "roles:read", "roles:edit", read, issue)
	delegate := seedUser(t, store, "local-author", "panel-only", "")
	pgBind(t, store, delegate, "panel-only")
	limited, _ := bindingTestRouter(t, store, delegate, reg)
	if w := rawBindingRequest(t, limited, "POST", "/roles/permissions/issuance-preview", body); w.Code != 403 || strings.Contains(w.Body.String(), "remote") {
		t.Fatalf("unauthorized remote review: %d %s", w.Code, w.Body)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE user_role_bindings SET user_id=? WHERE role_name=? AND user_id=?", second, role, first); err != nil {
		t.Fatal(err)
	}
	body["issuancePreview"] = preview.Preview
	if w := rawBindingRequest(t, h, "PATCH", "/roles/"+role, body); w.Code != 409 {
		t.Fatalf("changed assignee accepted: %d %s", w.Code, w.Body)
	}
	body["issuancePreview"] = reviewPanelIssuance(t, h, body).Preview
	if w := rawBindingRequest(t, h, "PATCH", "/roles/"+role, body); w.Code != 200 {
		t.Fatalf("fresh approval: %d %s", w.Code, w.Body)
	}
}
