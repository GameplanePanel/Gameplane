package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestScopeCapabilitiesFollowBindingAndEditGuards(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	adminID := bindingTestAdmin(t, store)
	admin, _ := bindingTestRouter(t, store, adminID, reg)
	actorID := seedUser(t, store, "delegate", assignedServersOnly, "")
	recipient := seedUser(t, store, "reader", assignedServersOnly, "")
	delegate, _ := bindingTestRouter(t, store, actorID, reg)
	ns := scope.DefaultNamespace
	query := "?cluster=remote&namespace=" + ns
	const role = "ordinary"
	commitScopeRole(t, admin, "create", "manager", query, map[string]any{
		"permissions": []string{"scopeRoles:read", "scopeRoles:create", "scopeRoles:edit", "scopeRoles:delete", "bindings:read", "bindings:assign", "bindings:revoke", "servers:inventory"},
	})
	commitScopeRole(t, admin, "create", role, query, map[string]any{"permissions": []string{"servers:inventory"}})
	commitScopeRole(t, admin, "create", "superior", query, map[string]any{"permissions": []string{"servers:write"}})
	assign := func(id int64, name string) {
		t.Helper()
		path := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
		body := addBindingReq{Cluster: "remote", Namespace: ns, RoleName: name}
		if rr := remoteBindingRequest(t, admin, http.MethodPost, path, body); rr.Code != http.StatusCreated {
			t.Fatal(rr.Code, rr.Body.String())
		}
	}
	assign(actorID, "manager")
	type roleProjection struct {
		Name                            string
		Assignable, Editable, Deletable *bool
	}
	checkRole := func(name string, assignable, editable, deletable bool) {
		t.Helper()
		rr := rawBindingRequest(t, delegate, http.MethodGet, "/scope-roles"+query, nil)
		var rows []roleProjection
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &rows) != nil {
			t.Fatalf("roles: %d %s", rr.Code, rr.Body)
		}
		for _, row := range rows {
			if row.Name != name {
				continue
			}
			if row.Assignable == nil || *row.Assignable != assignable || row.Editable == nil || *row.Editable != editable || row.Deletable == nil || *row.Deletable != deletable {
				t.Fatalf("incorrect actions on %s: %s", name, rr.Body)
			}
			return
		}
		t.Fatal("missing role", name)
	}
	checkBinding := func(handler http.Handler, id int64, active, revoke, rebind bool) {
		t.Helper()
		rr := rawBindingRequest(t, handler, http.MethodGet, "/scope-bindings"+query, nil)
		var rows []struct {
			UserID                int64
			RoleName              string
			Active                bool
			Revocable, Rebindable *bool
		}
		if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &rows) != nil {
			t.Fatalf("bindings: %d %s", rr.Code, rr.Body)
		}
		for _, row := range rows {
			if row.UserID != id || row.RoleName != role {
				continue
			}
			if row.Active != active || row.Revocable == nil || *row.Revocable != revoke || row.Rebindable == nil || *row.Rebindable != rebind {
				t.Fatalf("incorrect actions on %d: %s", id, rr.Body)
			}
			return
		}
		t.Fatal("missing binding", id)
	}
	previewEdit := func(want int) {
		t.Helper()
		body := map[string]any{"operation": "edit", "name": role, "description": "new label"}
		rr := rawBindingRequest(t, delegate, http.MethodPost, "/scope-roles/preview"+query, body)
		if rr.Code != want {
			t.Fatalf("edit: %d %s, want %d", rr.Code, rr.Body, want)
		}
	}
	checkRole(role, true, true, true)
	checkRole("manager", false, false, false)
	checkRole("superior", false, false, false)
	assign(recipient, role)
	checkRole(role, true, true, false)
	checkBinding(delegate, recipient, true, true, false)
	previewEdit(http.StatusOK)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace)
		VALUES ('held','supplemental',?,'remote',?)`, recipient, ns); err != nil {
		t.Fatal(err)
	}
	checkRole(role, true, false, false)
	checkBinding(delegate, recipient, true, false, false)
	previewEdit(http.StatusForbidden)
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM access_reset_review WHERE id='held'"); err != nil {
		t.Fatal(err)
	}
	assign(adminID, role)
	checkRole(role, true, false, false)
	checkBinding(delegate, adminID, true, false, false)
	checkBinding(admin, adminID, true, true, false)
	previewEdit(http.StatusForbidden)
	path := "/users/" + strconv.FormatInt(adminID, 10) + "/bindings/" + role + "/" + ns + "?cluster=remote"
	if rr := remoteBindingRequest(t, admin, http.MethodDelete, path, nil); rr.Code != http.StatusNoContent {
		t.Fatal(rr.Code, rr.Body.String())
	}
	checkRole(role, true, true, false)
	assign(actorID, role)
	checkRole(role, true, false, false)
	checkBinding(delegate, actorID, true, false, false)
	previewEdit(http.StatusForbidden)
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
		VALUES('blocked',?,'remote','remote-generation',?,?,'','','server.view','[]')`, actorID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	checkRole(role, false, false, false)
	checkBinding(delegate, recipient, true, false, false)
	remote, _ := reg.Get("remote")
	names := remote.Typed.CoreV1().Namespaces()
	if err := names.Delete(t.Context(), ns, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := names.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns, UID: "replacement"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	checkBinding(admin, recipient, false, false, true)
	commitScopeRole(t, admin, "create", "replacement", query, map[string]any{"permissions": []string{"servers:inventory"}})
	body := addBindingReq{Cluster: "remote", Namespace: ns, RoleName: "replacement", ReplaceRole: role, Rebind: true}
	path = "/users/" + strconv.FormatInt(recipient, 10) + "/bindings"
	if rr := remoteBindingRequest(t, admin, http.MethodPost, path, body); rr.Code != http.StatusCreated {
		t.Fatal(rr.Code, rr.Body.String())
	}
	var rows []scopeBindingRow
	rr := rawBindingRequest(t, admin, http.MethodGet, "/scope-bindings"+query, nil)
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &rows) != nil ||
		!slices.ContainsFunc(rows, func(row scopeBindingRow) bool {
			return row.UserID == recipient && row.RoleName == "replacement" && row.Active && row.NamespaceUID == "replacement"
		}) {
		t.Fatal("failed to replace stale assignment", rr.Body)
	}
}
