package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestScopeRoleOptionsLabelOnlyVisibleTemplateInstallations(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	remote, _ := reg.Get("remote")
	template := fleetObject("GameTemplate", "", "lakefront", "game-uid")
	template.Object["spec"] = map[string]any{"displayName": "Lakefront Survival"}
	if _, err := remote.Dynamic.Resource(kube.GVRs["templates"]).Create(t.Context(), template, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"remote-moderator": "Lakefront Survival", "other-moderator": "", "unseen-moderator": ""}
	for role, identity := range map[string]string{
		"remote-moderator": "installation:remote-generation/game-uid",
		"other-moderator":  "installation:another-registration/game-uid",
		"unseen-moderator": "installation:remote-generation/another-uid",
	} {
		if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO server_access_roles(id,name,template_identity,grants) SELECT ?,?,?,grants FROM server_access_roles WHERE id='viewer'", role, role, identity); err != nil {
			t.Fatal(err)
		}
	}
	read := rawBindingRequest(t, router, http.MethodGet, "/scope-roles/options?cluster=remote&namespace=*", nil)
	var opts scopeOptions
	if err := json.Unmarshal(read.Body.Bytes(), &opts); read.Code != http.StatusOK || err != nil {
		t.Fatalf("read options: %d %s", read.Code, read.Body)
	}
	for _, role := range opts.ServerRoles {
		if name, ok := want[role.ID]; ok {
			if role.TemplateName != name || role.Revision <= 0 {
				t.Fatalf("%s source name = %q, want %q", role.ID, role.TemplateName, name)
			}
			delete(want, role.ID)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing role options", want)
	}
}

func TestRemoteRoleOptionsIsolateForbiddenDestinationDiscovery(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	remote, _ := reg.Get("remote")
	remote.Typed.(*kubefake.Clientset).PrependReactor("list", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(corev1.Resource("secrets"), "", errors.New("cannot list destinations"))
	})
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	read := rawBindingRequest(t, router, http.MethodGet, "/scope-roles/options"+query, nil)
	var opts scopeOptions
	if err := json.Unmarshal(read.Body.Bytes(), &opts); read.Code != http.StatusOK || err != nil ||
		!slices.Equal(opts.UnavailableSelections, []string{"destinations:use"}) || !slices.Contains(opts.Permissions, "servers:inventory") || len(opts.Selections["destinations:use"]) != 0 {
		t.Fatalf("denied destination lookup must leave unrelated choices available: %d %s", read.Code, read.Body)
	}
	body := map[string]any{"operation": "create", "name": "destination-reader", "permissions": []string{"destinations:use"}, "selections": map[string][]string{"destinations:use": {"unverified"}}}
	preview := rawBindingRequest(t, router, http.MethodPost, "/scope-roles/preview"+query, body)
	if preview.Code != http.StatusForbidden {
		t.Fatalf("an unverified destination must still be refused: %d %s", preview.Code, preview.Body)
	}
}

func TestReservedPrimaryRoleCannotBeAssignedToAWorkload(t *testing.T) {
	store := newTestStore(t)
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), bindingTestRegistry())
	subject := seedUser(t, store, "restricted-player", assignedServersOnly, "")
	path := "/users/" + strconv.FormatInt(subject, 10) + "/bindings"
	query := "?cluster=remote&namespace=*"
	read := rawBindingRequest(t, router, http.MethodGet, "/scope-roles"+query, nil)
	var roles []workloadRole
	if err := json.Unmarshal(read.Body.Bytes(), &roles); read.Code != http.StatusOK || err != nil || slices.ContainsFunc(roles, func(r workloadRole) bool { return r.Name == assignedServersOnly }) {
		t.Fatalf("reserved role listed or role list unavailable: %d %s", read.Code, read.Body)
	}
	if r := rawBindingRequest(t, router, http.MethodPost, path+"/preview", addBindingReq{Cluster: "remote", Namespace: "*", RoleName: assignedServersOnly}); r.Code != http.StatusBadRequest {
		t.Fatalf("reserved role was assignable: %d %s", r.Code, r.Body)
	}
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES(?,?,'remote','*','workload','remote-generation','')`, subject, assignedServersOnly); err != nil {
		t.Fatal(err)
	}
	if r := remoteBindingRequest(t, router, http.MethodDelete, path+"/"+assignedServersOnly+"/*?kind=workload&cluster=remote", nil); r.Code != http.StatusNoContent {
		t.Fatalf("historical supplemental binding could not be removed: %d %s", r.Code, r.Body)
	}
}

// The primary and workload rows may use the same user, role and local/*
// simultaneously. Both OIDC-like primary synchronization and revocation
// must address just the intended row.
func TestWorkloadBindingCoexistsWithLogicalPrimary(t *testing.T) {
	store := newTestStore(t)
	seedRole(t, store, "placement-reader", "servers:read")
	person := seedUser(t, store, "casey", "placement-reader", "")
	if err := store.SetClusterRoleBinding(t.Context(), nil, person, "local", "placement-reader"); err != nil {
		t.Fatal(err)
	}
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), bindingTestRegistry())
	path := "/users/" + strconv.FormatInt(person, 10) + "/bindings"
	req := addBindingReq{RoleName: "placement-reader", Namespace: "*", Cluster: "local"}
	if rr := remoteBindingRequest(t, router, http.MethodPost, path, req); rr.Code != 201 {
		t.Fatalf("workload assignment: %d %s", rr.Code, rr.Body)
	}
	if err := store.SetClusterRoleBinding(t.Context(), nil, person, "local", "placement-reader"); err != nil {
		t.Fatal(err)
	}
	count := func(want int) {
		t.Helper()
		var got int
		if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM user_role_bindings WHERE user_id=? AND role_name='placement-reader' AND cluster='local' AND namespace='*'", person).Scan(&got); err != nil || got != want {
			t.Fatalf("rows=%d want %d: %v", got, want, err)
		}
	}
	count(2)
	if rr := remoteBindingRequest(t, router, http.MethodDelete, path+"/placement-reader/*?cluster=local", nil); rr.Code != 204 {
		t.Fatalf("workload removal: %d %s", rr.Code, rr.Body)
	}
	count(1)
	if rr := remoteBindingRequest(t, router, http.MethodDelete, path+"/placement-reader/*?cluster=local", nil); rr.Code != 400 {
		t.Fatalf("primary removal: %d %s", rr.Code, rr.Body)
	}
}

func commitScopeRole(t *testing.T, r http.Handler, verb, name, query string, body map[string]any) scopeRoleChange {
	t.Helper()
	body["name"] = name
	body["operation"] = verb
	rr := rawBindingRequest(t, r, http.MethodPost, "/scope-roles/preview"+query, body)
	if rr.Code != http.StatusOK {
		t.Fatalf("preview %s %s: HTTP %d %s", verb, name, rr.Code, rr.Body)
	}
	var preview scopeRoleChange
	if err := json.Unmarshal(rr.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	body["preview"] = preview.Preview
	method, path, status := http.MethodPost, "/scope-roles", http.StatusCreated
	switch verb {
	case "edit":
		method, path, status = http.MethodPut, "/scope-roles/"+name, http.StatusOK
	case "delete":
		method, path, status = http.MethodDelete, "/scope-roles/"+name, http.StatusNoContent
		query += "&preview=" + url.QueryEscape(preview.Preview)
		body = nil
	}
	rr = rawBindingRequest(t, r, method, path+query, body)
	if rr.Code != status {
		t.Fatalf("commit %s %s: HTTP %d %s", verb, name, rr.Code, rr.Body)
	}
	return preview
}

func TestScopedRoleTargetSelectionsReplacedAndDeleted(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	// SQLite must clean up without cascades. PostgreSQL enforces the
	// foreign keys throughout the same create, edit and delete sequence.
	if store.Driver == "sqlite" {
		if _, err := store.DB.ExecContext(ctx, "PRAGMA foreign_keys=OFF"); err != nil {
			t.Fatal(err)
		}
	}
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), bindingTestRegistry())
	const role = "selected-security"
	const permission = "servers:security"
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	check := func(want ...string) {
		t.Helper()
		got, err := readTargetSelections(ctx, store.DB, role)
		if err != nil || !slices.Equal(got[permission], want) {
			t.Fatalf("persisted target selections = %v, want %v (err %v)", got, want, err)
		}
	}
	commitScopeRole(t, router, "create", role, query, map[string]any{
		"permissions": []string{permission},
		"selections":  map[string][]string{permission: {"runAsGroup", "runAsUser"}},
	})
	commitScopeRole(t, router, "edit", role, query, map[string]any{
		"selections": map[string][]string{permission: {"runAsUser"}},
	})
	check("runAsUser")
	commitScopeRole(t, router, "delete", role, query, map[string]any{})
	check()
	commitScopeRole(t, router, "create", role, query, map[string]any{"permissions": []string{"servers:inventory"}})
	check()
}

func TestScopedRoleInheritanceAndStalePreview(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	r, sessions := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	person := seedUser(t, store, "alex", "", "")
	path := "/users/" + strconv.FormatInt(person, 10) + "/bindings"
	role := "staging-maintainer"
	commitScopeRole(t, r, "create", role, query, map[string]any{"permissions": []string{"servers:create"}, "serverRoleIds": []string{"power-user"}})
	if ok, err := (db.Roles{Reader: store.DB}).PanelRoleExists(t.Context(), role); err != nil || ok {
		t.Fatalf("scoped role eligible as primary: %v %v", ok, err)
	}
	body := addBindingReq{RoleName: role, Namespace: scope.DefaultNamespace, Cluster: "remote"}
	rr := rawBindingRequest(t, r, http.MethodPost, path+"/preview", body)
	var preview bindingChange
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &preview) != nil || preview.Preview == "" {
		t.Fatalf("prepare assignment: HTTP %d %s", rr.Code, rr.Body)
	}
	commitScopeRole(t, r, "edit", role, query, map[string]any{"serverRoleIds": []string{"viewer"}})
	body.Preview = preview.Preview
	if rr := rawBindingRequest(t, r, http.MethodPost, path, body); rr.Code != http.StatusConflict {
		t.Fatalf("stale preview: %d %s", rr.Code, rr.Body)
	}
	if rr := remoteBindingRequest(t, r, http.MethodPost, path, body); rr.Code != 201 {
		t.Fatalf("assign: %d %s", rr.Code, rr.Body)
	}
	edited := commitScopeRole(t, r, "edit", role, query, map[string]any{"serverRoleIds": []string{}})
	if edited.Assignments != 1 || len(edited.Before.ServerRoles) != 1 || len(edited.After.ServerRoles) != 0 {
		t.Fatalf("inheritance removal: %+v", edited)
	}
	user := loadedBindingUser(t, sessions, person)
	if !user.Can("servers:create", true, "remote", scope.DefaultNamespace) || user.Can("servers:read", true, "remote", scope.DefaultNamespace) {
		t.Fatal("infrastructure-only grant should permit creation without inventory")
	}
	remote, _ := reg.Get("remote")
	ns := remote.Typed.CoreV1().Namespaces()
	if err := ns.Delete(t.Context(), scope.DefaultNamespace, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ns.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: scope.DefaultNamespace, UID: "replacement"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if loadedBindingUser(t, sessions, person).Can("servers:create", true, "remote", scope.DefaultNamespace) {
		t.Fatal("same-name namespace replacement inherited exact binding")
	}
}

func TestWorkloadAssignmentInventoryAndRoleOptions(t *testing.T) {
	store := newTestStore(t)
	reg := bindingTestRegistry()
	admin, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	actor := seedUser(t, store, "scope-delegate", "", "")
	role := "namespace-maintainer"
	commitScopeRole(t, admin, "create", role, query, map[string]any{"permissions": []string{"bindings:read", "scopeRoles:read", "scopeRoles:create", "servers:read"}, "serverRoleIds": []string{"power-user"}})
	if rr := remoteBindingRequest(t, admin, http.MethodPost, "/users/"+strconv.FormatInt(actor, 10)+"/bindings", addBindingReq{RoleName: role, Cluster: "remote", Namespace: scope.DefaultNamespace}); rr.Code != 201 {
		t.Fatal(rr.Code, rr.Body.String())
	}
	router, _ := bindingTestRouter(t, store, actor, reg)
	rr := rawBindingRequest(t, router, http.MethodGet, "/scope-roles/options"+query, nil)
	var opts scopeOptions
	if err := json.Unmarshal(rr.Body.Bytes(), &opts); err != nil || rr.Code != 200 {
		t.Fatal(rr.Code, rr.Body.String())
	}
	if !slices.Contains(opts.Permissions, "servers:read") || slices.Contains(opts.Permissions, "cluster:manage") || !slices.ContainsFunc(opts.ServerRoles, func(role scopeRoleOption) bool { return role.ID == "power-user" }) || slices.ContainsFunc(opts.ServerRoles, func(role scopeRoleOption) bool { return role.ID == "administrator" }) {
		t.Fatalf("options %+v", opts)
	}
	var grouped []string
	for _, group := range opts.Groups {
		for _, perm := range group.Permissions {
			if group.Label == "" || perm.Label == "" {
				t.Fatal("scoped options missing display labels", group)
			}
			grouped = append(grouped, perm.Key)
		}
	}
	slices.Sort(grouped)
	if !slices.Equal(grouped, opts.Permissions) {
		t.Fatalf("grouped duties %v do not match transferable duties %v", grouped, opts.Permissions)
	}
	rr = rawBindingRequest(t, router, http.MethodGet, "/scope-bindings"+query, nil)
	var rows []scopeBindingRow
	if err := json.Unmarshal(rr.Body.Bytes(), &rows); err != nil || rr.Code != 200 || len(rows) != 1 || !rows[0].Active || rows[0].Username != "scope-delegate" {
		t.Fatal(rr.Code, rr.Body.String())
	}
	if rr := rawBindingRequest(t, router, http.MethodGet, "/scope-bindings?cluster=remote&namespace=*", nil); rr.Code != 403 {
		t.Fatal("exact assignment enumerated whole cluster", rr.Code)
	}
}

func TestRetiredServerRoleRejectsNewIndirectAssignees(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	r, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), bindingTestRegistry())
	const custom = "match-observer"
	const scoped = "observers"
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO server_access_roles(id,name,grants) SELECT ?,'Match observer',grants FROM server_access_roles WHERE id='viewer'", custom); err != nil {
		t.Fatal(err)
	}
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	commitScopeRole(t, r, "create", scoped, query, map[string]any{"serverRoleIds": []string{custom}})
	assign := func(name string) int {
		t.Helper()
		subject := seedUser(t, store, name, "", "")
		path := "/users/" + strconv.FormatInt(subject, 10) + "/bindings"
		return remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: scoped, Cluster: "remote", Namespace: scope.DefaultNamespace}).Code
	}
	if got := assign("earlier"); got != http.StatusCreated {
		t.Fatalf("assign before retirement: %d", got)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE server_access_roles SET retired=1 WHERE id=?", custom); err != nil {
		t.Fatal(err)
	}
	rr := rawBindingRequest(t, r, http.MethodGet, "/scope-roles"+query, nil)
	var roles []scopeRoleProjection
	if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &roles) != nil ||
		!slices.ContainsFunc(roles, func(v scopeRoleProjection) bool {
			return v.Name == scoped && !v.Assignable && v.Editable && !v.Deletable
		}) {
		t.Fatalf("retired reference still assignable or could not be edited: %d %s", rr.Code, rr.Body)
	}
	if got := assign("later"); got != http.StatusNotFound {
		t.Fatalf("assign via retired reference: %d", got)
	}
	proposed := map[string]any{"operation": "create", "name": "new-observers", "serverRoleIds": []string{custom}}
	if rr := rawBindingRequest(t, r, http.MethodPost, "/scope-roles/preview"+query, proposed); rr.Code != http.StatusNotFound {
		t.Fatalf("add retired reference to another role: %d %s", rr.Code, rr.Body)
	}
	var count int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_role_bindings WHERE role_name=? AND binding_kind='workload'", scoped).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected the original binding to survive: %d %v", count, err)
	}
}
