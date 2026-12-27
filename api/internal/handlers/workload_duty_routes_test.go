package handlers

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestScopedAdministrationDutiesThroughHTTP(t *testing.T) {
	const ns = "gameplane-games"
	const query = "?cluster=remote&namespace=" + ns
	for _, duty := range []string{"scopeRoles:read", "scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete", "bindings:read", "bindings:assign", "bindings:revoke"} {
		t.Run(duty, func(t *testing.T) {
			store, reg := newTestStore(t), bindingTestRegistry()
			adminID := bindingTestAdmin(t, store)
			admin, _ := bindingTestRouter(t, store, adminID, reg)
			lead := seedUser(t, store, "lead", assignedServersOnly, "")
			subject := seedUser(t, store, "subject", assignedServersOnly, "")
			actorPath := "/users/" + strconv.FormatInt(lead, 10) + "/bindings"
			path := "/users/" + strconv.FormatInt(subject, 10) + "/bindings"
			selection := addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "placement"}
			perms := []string{"servers:inventory", duty}
			switch duty {
			case "bindings:assign", "bindings:revoke":
				perms = append(perms, "bindings:read", "scopeRoles:read")
			case "scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete":
				perms = append(perms, "scopeRoles:read")
			}
			commitScopeRole(t, admin, "create", "scope-manager", query, map[string]any{"permissions": perms})
			commitScopeRole(t, admin, "create", "placement", query, map[string]any{"permissions": []string{"servers:inventory"}})
			if w := remoteBindingRequest(t, admin, "POST", actorPath, addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "scope-manager"}); w.Code != 201 {
				t.Fatal(w.Code, w.Body.String())
			}
			if duty == "bindings:revoke" {
				if w := remoteBindingRequest(t, admin, "POST", path, selection); w.Code != 201 {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			actor, _ := bindingTestRouter(t, store, lead, reg)
			check := func(method, route string, body any, status int) []byte {
				t.Helper()
				w := rawBindingRequest(t, actor, method, route, body)
				if w.Code != status {
					t.Fatalf("%s %s: %d want %d: %s", method, route, w.Code, status, w.Body)
				}
				return w.Body.Bytes()
			}
			role := func(op string) map[string]any {
				return map[string]any{"name": "placement", "operation": op, "permissions": []string{"servers:inventory"}}
			}
			binding := func(op string) addBindingReq { b := selection; b.Operation = op; return b }
			switch duty {
			case "scopeRoles:read":
				check("GET", "/scope-roles"+query, nil, 200)
				check("GET", "/scope-bindings"+query, nil, 403)
				check("POST", "/scope-roles/preview"+query, role("edit"), 403)
			case "scopeRoles:create":
				check("POST", "/scope-roles/preview"+query, map[string]any{
					"name": "further-delegation", "operation": "create", "permissions": []string{"scopeRoles:create"},
				}, http.StatusForbidden)
				commitScopeRole(t, actor, "create", "new-placement", query, map[string]any{"permissions": []string{"servers:inventory"}})
				check("POST", "/scope-roles/preview"+query, role("edit"), 403)
			case "scopeRoles:edit":
				commitScopeRole(t, actor, "edit", "placement", query, map[string]any{"description": "current placement"})
				check("POST", "/scope-roles/preview"+query, role("delete"), 403)
			case "scopeRoles:delete":
				raw := check("POST", "/scope-roles/preview"+query, role("delete"), 200)
				var p struct{ Preview string }
				if err := json.Unmarshal(raw, &p); err != nil {
					t.Fatal(err)
				}
				check("DELETE", "/scope-roles/placement"+query+"&preview="+url.QueryEscape(p.Preview), nil, 204)
				check("POST", "/scope-roles/preview"+query, role("create"), 403)
			case "bindings:read":
				check("GET", "/scope-bindings"+query, nil, 200)
				check("GET", "/scope-roles"+query, nil, 403)
				check("POST", path+"/preview", binding("assign"), 403)
			case "bindings:assign":
				check("POST", path+"/preview", addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "scope-manager"}, http.StatusForbidden)
				hidden := check("POST", "/users/"+strconv.FormatInt(adminID, 10)+"/bindings/preview", binding("assign"), http.StatusNotFound)
				missing := check("POST", "/users/999999/bindings/preview", binding("assign"), http.StatusNotFound)
				if string(hidden) != string(missing) {
					t.Fatalf("protected target disclosed: %s vs %s", hidden, missing)
				}
				if w := remoteBindingRequest(t, actor, http.MethodPost, path, selection); w.Code != 201 {
					t.Fatal(w.Code, w.Body.String())
				}
				check("POST", path+"/preview", binding("revoke"), 403)
				check("POST", actorPath+"/preview", binding("assign"), 403)
			case "bindings:revoke":
				if w := remoteBindingRequest(t, actor, http.MethodDelete, path+"/placement/"+ns+"?kind=workload&cluster=remote", nil); w.Code != 204 {
					t.Fatal(w.Code, w.Body.String())
				}
				check("POST", path+"/preview", binding("assign"), 403)
			}
			root := "/scope-roles"
			if duty == "bindings:read" || duty == "bindings:revoke" || duty == "bindings:assign" {
				root = "/scope-bindings"
			}
			check("GET", root+"?cluster="+scope.DefaultCluster+"&namespace="+ns, nil, 403)
			check("GET", root+"?cluster=remote&namespace=*", nil, 403)
		})
	}
}
