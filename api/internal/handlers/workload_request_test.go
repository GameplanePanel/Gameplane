package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestScopeChangesRejectAmbiguousRequests(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	recipient := seedUser(t, store, "recipient", assignedServersOnly, "")
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	const role = "sample-scope"
	commitScopeRole(t, admin, "create", role, query, map[string]any{"permissions": []string{"servers:inventory"}})
	const rolePath = "/scope-roles"
	bindingPath := "/users/" + strconv.FormatInt(recipient, 10) + "/bindings"
	binding := addBindingReq{RoleName: role, Cluster: "remote", Namespace: ns}
	preview := func(path string, body any) string {
		t.Helper()
		w := rawBindingRequest(t, admin, http.MethodPost, path, body)
		var result struct{ Preview string }
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Preview == "" {
			t.Fatal(w.Code, w.Body)
		}
		return result.Preview
	}
	edit := map[string]any{"operation": "edit", "name": role, "description": "updated"}
	editToken := preview(rolePath+"/preview"+query, edit)
	bindingToken := preview(bindingPath+"/preview", binding)
	reject := func(method, path, raw string) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(raw))
		w := httptest.NewRecorder()
		admin.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s %s got %d %s", method, path, raw, w.Code, w.Body)
		}
	}
	for _, extra := range []string{
		`"unknown":true`, `"NAME":"sample-scope"`, `"opEration":"edit"`,
		`"selections":{"permissions":[],"permissions":[]}`,
	} {
		payload := fmt.Sprintf(`{"name":%q,"operation":"edit","description":"updated","preview":%q,%s}`, role, editToken, extra)
		reject(http.MethodPost, rolePath+"/preview"+query, payload)
		reject(http.MethodPut, rolePath+"/"+role+query, payload)
	}
	reject(http.MethodPut, rolePath+"/"+role+query, fmt.Sprintf(`{"name":"different","operation":"edit","description":"updated","preview":%q}`, editToken))
	reject(http.MethodPut, rolePath+"/"+role+query, fmt.Sprintf(`{"name":%q,"operation":"delete","description":"updated","preview":%q}`, role, editToken))
	reject(http.MethodPost, rolePath+query, `{"name":"different","operation":"edit"}`)
	reject(http.MethodPost, rolePath+"/preview"+query, `{"operation":"create","name":"another"}{}`)
	for _, extra := range []string{`"unknown":true`, `"RoleName":"sample-scope"`, `"Cluster":"remote"`, `"operation":"revoke","operation":"assign"`} {
		payload := fmt.Sprintf(`{"roleName":%q,"cluster":"remote","namespace":%q,"preview":%q,%s}`, role, ns, bindingToken, extra)
		reject(http.MethodPost, bindingPath+"/preview", payload)
		reject(http.MethodPost, bindingPath, payload)
	}
	valid, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	reject(http.MethodPost, bindingPath+"/preview", string(valid)+" []")
	// A rejected body must not consume the original, unambiguous receipt.
	binding.Preview = bindingToken
	if w := rawBindingRequest(t, admin, http.MethodPost, bindingPath, binding); w.Code != http.StatusCreated {
		t.Fatal(w.Code, w.Body)
	}
	// PUT may omit the path name and operation. Changes after the first
	// preview require a fresh confirmation even with these defaults.
	editToken = preview(rolePath+"/preview"+query, edit)
	if w := rawBindingRequest(t, admin, http.MethodPut, rolePath+"/"+role+query, map[string]any{"description": "updated", "preview": editToken}); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
}

func TestBindingMutationsNeedBothScopedViews(t *testing.T) {
	for _, tc := range []struct {
		name    string
		views   []string
		verb    string
		allowed bool
	}{
		{"panel reads only", nil, "users:manage", false},
		{"without scoped role read", []string{"bindings:read"}, "bindings:assign", false},
		{"without scoped binding read", []string{"scopeRoles:read"}, "bindings:assign", false},
		{"panel manager with scoped reads", []string{"scopeRoles:read", "bindings:read"}, "users:manage", true},
		{"delegate with scoped reads", []string{"scopeRoles:read", "bindings:read"}, "bindings:assign", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, reg := newTestStore(t), bindingTestRegistry()
			admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
			ns := scope.DefaultNamespace
			query := "?cluster=remote&namespace=" + ns
			recipient := seedUser(t, store, "subject", assignedServersOnly, "")
			permissions := []string{"users:read", "roles:read"}
			scoped := append([]string{"servers:inventory"}, tc.views...)
			if tc.verb == "users:manage" {
				permissions = append(permissions, tc.verb)
			} else {
				scoped = append(scoped, tc.verb, "bindings:revoke")
			}
			seedRole(t, store, "manager", permissions...)
			member := seedUser(t, store, "manager", "manager", "")
			pgBind(t, store, member, "manager")
			commitScopeRole(t, admin, "create", "scope-access", query, map[string]any{"permissions": scoped})
			commitScopeRole(t, admin, "create", "inventory", query, map[string]any{"permissions": []string{"servers:inventory"}})
			path := func(uid int64) string { return "/users/" + strconv.FormatInt(uid, 10) + "/bindings" }
			body := addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "scope-access"}
			if rr := remoteBindingRequest(t, admin, http.MethodPost, path(member), body); rr.Code != http.StatusCreated {
				t.Fatal(rr.Code, rr.Body)
			}
			delegate, _ := bindingTestRouter(t, store, member, reg)
			body.RoleName = "inventory"
			assigned, revoked := http.StatusForbidden, http.StatusForbidden
			if tc.allowed {
				assigned, revoked = http.StatusCreated, http.StatusNoContent
			}
			if rr := remoteBindingRequest(t, delegate, http.MethodPost, path(recipient), body); rr.Code != assigned {
				t.Fatalf("assign got %d %s want %d", rr.Code, rr.Body, assigned)
			}
			if !tc.allowed {
				if rr := remoteBindingRequest(t, admin, http.MethodPost, path(recipient), body); rr.Code != http.StatusCreated {
					t.Fatal(rr.Code, rr.Body)
				}
			}
			if rr := remoteBindingRequest(t, delegate, http.MethodDelete, path(recipient)+"/inventory/"+ns+"?kind=workload&cluster=remote", nil); rr.Code != revoked {
				t.Fatalf("revoke got %d %s want %d", rr.Code, rr.Body, revoked)
			}
		})
	}
}
