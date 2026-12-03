package handlers

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestAuditDutyIsBoundToTheVerifiedNamespace(t *testing.T) {
	original := scope.AllowedNamespaces
	scope.AllowedNamespaces = append(append([]string{}, original...), "sibling-games")
	t.Cleanup(func() { scope.AllowedNamespaces = original })
	store, reg := newTestStore(t), bindingTestRegistry()
	admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	ns := scope.DefaultNamespace
	commitScopeRole(t, admin, "create", "audit-reader", "?cluster=remote&namespace="+ns, map[string]any{"permissions": []string{"audit:scope:read"}})
	id := seedUser(t, store, "scoped-auditor", assignedServersOnly, "")
	pgBind(t, store, id, assignedServersOnly)
	grant := remoteBindingRequest(t, admin, http.MethodPost, "/users/"+strconv.FormatInt(id, 10)+"/bindings", addBindingReq{RoleName: "audit-reader", Cluster: "remote", Namespace: ns})
	if grant.Code != 201 {
		t.Fatalf("assign auditor: %d %s", grant.Code, grant.Body)
	}
	caller, _ := bindingTestRouter(t, store, id, reg)
	for _, tc := range []struct {
		path string
		want int
	}{
		{"/scope-audit?cluster=remote&namespace=" + ns, 200},
		{"/scope-audit?cluster=remote&namespace=sibling-games", 403},
		{"/scope-audit?cluster=local&namespace=" + ns, 403},
		{"/scope-bindings?cluster=remote&namespace=" + ns, 403},
	} {
		got := rawBindingRequest(t, caller, http.MethodGet, tc.path, nil)
		if got.Code != tc.want {
			t.Errorf("%s returned %d want %d: %s", tc.path, got.Code, tc.want, got.Body)
		}
	}
}
