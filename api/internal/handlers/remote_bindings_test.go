package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

func remoteBindingFixture(t *testing.T) (http.Handler, *db.Store, *auth.SessionStore, int64, *kube.Registry) {
	t.Helper()
	store := newTestStore(t)
	id := seedUser(t, store, "remote-reader", "viewer", "")
	if err := store.SetClusterRoleBinding(t.Context(), nil, id, "local", "viewer"); err != nil {
		t.Fatal(err)
	}
	reg := bindingTestRegistry()
	r, sessions := bindingTestRouter(t, store, bindingTestAdmin(t, store), reg)
	return r, store, sessions, id, reg
}

func remoteBindingRequest(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	path, body = withBindingPreview(method, path, body, func(p string, b any) (int, []byte) {
		reply := rawBindingRequest(t, r, http.MethodPost, p, b)
		return reply.Code, reply.Body.Bytes()
	})
	return rawBindingRequest(t, r, method, path, body)
}

func rawBindingRequest(t *testing.T, r http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		// The role-change race calls this helper from worker goroutines.
		t.Errorf("encode binding request: %v", err)
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusInternalServerError)
		return rec
	}
	req := httptest.NewRequestWithContext(t.Context(), method, path, bytes.NewReader(encoded))
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr
}

func createRemoteRole(t *testing.T, r http.Handler, name string, permissions []string) {
	t.Helper()
	body := map[string]any{"name": name, "permissions": permissions}
	if slices.Contains(permissions, "cluster:manage") {
		body["operation"] = "create"
		body["issuancePreview"] = reviewPanelIssuance(t, r, body).Preview
	}
	rr := remoteBindingRequest(t, r, http.MethodPost, "/roles", body)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create role: status=%d body=%s", rr.Code, rr.Body)
	}
}

func loadedBindingUser(t *testing.T, sessions *auth.SessionStore, id int64) *auth.User {
	t.Helper()
	perms, err := sessions.LoadPerms(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return &auth.User{ID: id, Perms: perms}
}

func TestRemoteBindings_GrantAndRevokePreservePrimaryRole(t *testing.T) {
	r, store, sessions, id, reg := remoteBindingFixture(t)
	createRemoteRole(t, r, "cluster-reader", []string{"cluster:read", "servers:read"})
	path := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
	token, _, err := sessions.Create(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	reg.SetWithUID("remote", "remote-generation", inventoryClient("remote-node", "v1.31.2", "7Gi"))
	readRouter := chi.NewRouter()
	readRouter.Use(sessions.Authenticate)
	readRouter.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountCluster(readRouter, reg, store, "test", false, "")
	readInventory := func(want int) {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/cluster?cluster=remote", nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		reply := httptest.NewRecorder()
		readRouter.ServeHTTP(reply, req)
		if reply.Code != want {
			t.Fatalf("existing session inventory status=%d want=%d body=%s", reply.Code, want, reply.Body)
		}
		if want == 200 && !strings.Contains(reply.Body.String(), "remote-node") {
			t.Fatalf("expected inventory of the selected registration, got %s", reply.Body)
		}
	}
	readInventory(http.StatusForbidden)
	rr := remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: "cluster-reader", Namespace: "*", Cluster: "remote"})
	if rr.Code != http.StatusCreated || sessionCount(t, store, id) != 1 {
		t.Fatalf("grant: status=%d body=%s", rr.Code, rr.Body)
	}
	u := loadedBindingUser(t, sessions, id)
	if !u.Can("cluster:read", true, "remote", "") || !u.Can("servers:read", true, "remote", "gameplane-games") || u.Can("cluster:read", true, "other", "") || u.Can("users:manage", false, "", "") {
		t.Fatal("scoped grant did not resolve to the intended remote permissions")
	}
	readInventory(http.StatusOK)
	rr = remoteBindingRequest(t, r, http.MethodGet, path, nil)
	var bindings []bindingDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &bindings); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusOK || len(bindings) != 2 {
		t.Fatalf("bindings=%+v status=%d", bindings, rr.Code)
	}
	rr = remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: "cluster-reader", Namespace: "*", Cluster: "remote"})
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d", rr.Code)
	}
	for _, suffix := range []string{"", "?cluster=local"} {
		rr = remoteBindingRequest(t, r, http.MethodDelete, path+"/viewer/*"+suffix, nil)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("primary removal: status=%d", rr.Code)
		}
	}
	rr = remoteBindingRequest(t, r, http.MethodDelete, path+"/cluster-reader/*?cluster=remote", nil)
	if rr.Code != http.StatusNoContent || sessionCount(t, store, id) != 1 {
		t.Fatalf("revoke: status=%d body=%s", rr.Code, rr.Body)
	}
	u = loadedBindingUser(t, sessions, id)
	if u.Can("cluster:read", true, "remote", "") || !u.Can("cluster:read", true, "local", "") {
		t.Fatal("revocation changed the wrong cluster")
	}
	readInventory(http.StatusForbidden)
	var primary string
	if err := store.DB.QueryRowContext(t.Context(), `SELECT role FROM users WHERE id = ?`, id).Scan(&primary); err != nil || primary != "viewer" {
		t.Fatalf("primary=%s err=%v", primary, err)
	}

	// A reissued grant belongs to the previous registration. Keep both the
	// browser and the cluster name unchanged while replacing that registration.
	rr = remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: "cluster-reader", Namespace: "*", Cluster: "remote"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("regrant: %d %s", rr.Code, rr.Body)
	}
	readInventory(http.StatusOK)
	registrations := reg.Management().Clusters()
	if err := registrations.Delete(t.Context(), "remote", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement := newCluster("remote", nil, nil)
	replacement.SetUID("replacement")
	if _, err := registrations.Create(t.Context(), replacement, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	client := inventoryClient("replacement-node", "v1.32.1", "8Gi")
	reg.SetWithUID("remote", replacement.GetUID(), client)
	calls := kubeClientCalls(t, client)
	readInventory(http.StatusForbidden)
	if kubeClientCalls(t, client) != calls {
		t.Fatal("a predecessor grant queried the replacement inventory")
	}
}

func TestRemoteBindings_RejectGlobalRolesAndNonRemoteTargets(t *testing.T) {
	r, store, sessions, id, _ := remoteBindingFixture(t)
	createRemoteRole(t, r, "cluster-reader", []string{"cluster:read"})
	for _, permission := range []string{"users:manage", "roles:manage", "config:manage", "cluster:manage"} {
		resource, _, _ := strings.Cut(permission, ":")
		createRemoteRole(t, r, "global-"+resource, []string{permission})
	}
	path := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
	for _, tc := range []addBindingReq{
		{RoleName: "admin", Namespace: "*", Cluster: "remote"},
		{RoleName: "viewer", Namespace: "*", Cluster: "remote"},
		{RoleName: "global-users", Namespace: "*", Cluster: "remote"},
		{RoleName: "global-roles", Namespace: "*", Cluster: "remote"},
		{RoleName: "global-config", Namespace: "*", Cluster: "remote"},
		{RoleName: "global-cluster", Namespace: "*", Cluster: "remote"},
		{RoleName: "cluster-reader", Namespace: "*", Cluster: "*"},
		{RoleName: "cluster-reader", Namespace: "*", Cluster: "missing"},
	} {
		rr := remoteBindingRequest(t, r, http.MethodPost, path, tc)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%+v: status=%d body=%s", tc, rr.Code, rr.Body)
		}
	}
	if loadedBindingUser(t, sessions, id).Can("cluster:read", true, "remote", "") {
		t.Fatal("rejected grant persisted")
	}
	// A historical row cannot be targeted by the new workload revoke API.
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id, role_name, cluster, namespace) VALUES (?, 'admin', 'remote', '*')`, id); err != nil {
		t.Fatal(err)
	}
	rr := remoteBindingRequest(t, r, http.MethodDelete, path+"/admin/*?cluster=remote", nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("legacy global removal status=%d", rr.Code)
	}
}

func TestRemoteBindings_ModuleAndTemplateRoleGrantsStayOnSelectedCluster(t *testing.T) {
	r, _, sessions, id, _ := remoteBindingFixture(t)
	permissions := []string{"modules:read", "modules:manage", "templates:read", "templates:write"}
	before := loadedBindingUser(t, sessions, id)
	createRemoteRole(t, r, "remote-catalog", permissions)
	path := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
	granted := remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: "remote-catalog", Namespace: "*", Cluster: "remote"})
	if granted.Code != http.StatusCreated {
		t.Fatalf("remote catalog grant: %d %s", granted.Code, granted.Body)
	}
	u := loadedBindingUser(t, sessions, id)
	for _, permission := range permissions {
		if !u.Can(permission, false, "remote", "") {
			t.Errorf("remote role did not grant %s", permission)
		}
		if u.Can(permission, false, "other", "") {
			t.Errorf("remote role leaked %s to other cluster", permission)
		}
		if u.Can(permission, false, "local", "") != before.Can(permission, false, "local", "") {
			t.Errorf("remote role changed primary local grant for %s", permission)
		}
	}
	for _, permission := range []string{"users:manage", "roles:manage", "config:manage", "cluster:manage"} {
		if u.Can(permission, false, "", "") {
			t.Errorf("remote catalog role conferred central %s", permission)
		}
	}
	// A bound role can gain another target-scoped catalog permission while
	// central administration remains forbidden by the role-edit guards.
	updated := remoteBindingRequest(t, r, http.MethodPatch, "/roles/remote-catalog", map[string]any{"permissions": []string{"modules:read", "templates:read"}})
	if updated.Code != http.StatusOK {
		t.Fatalf("catalog role read-only edit: %d %s", updated.Code, updated.Body)
	}
	u = loadedBindingUser(t, sessions, id)
	if u.Can("modules:manage", false, "remote", "") || u.Can("templates:write", false, "remote", "") || !u.Can("templates:read", false, "remote", "") {
		t.Fatal("catalog role edit failed to revoke writes while preserving reads")
	}
	updated = remoteBindingRequest(t, r, http.MethodPatch, "/roles/remote-catalog", map[string]any{"permissions": permissions})
	if updated.Code != http.StatusOK {
		t.Fatalf("catalog role target-scoped edit: %d %s", updated.Code, updated.Body)
	}
	for _, permission := range []string{"users:manage", "roles:manage", "config:manage", "cluster:manage"} {
		denied := remoteBindingRequest(t, r, http.MethodPatch, "/roles/remote-catalog", map[string]any{"permissions": []string{"modules:read", permission}})
		if denied.Code != http.StatusBadRequest {
			t.Errorf("catalog role widened to %s: %d %s", permission, denied.Code, denied.Body)
		}
	}
	revoked := remoteBindingRequest(t, r, http.MethodDelete, path+"/remote-catalog/*?cluster=remote", nil)
	if revoked.Code != http.StatusNoContent {
		t.Fatalf("catalog role revoke: %d %s", revoked.Code, revoked.Body)
	}
	u = loadedBindingUser(t, sessions, id)
	for _, permission := range permissions {
		if u.Can(permission, false, "remote", "") {
			t.Errorf("revoked remote permission survived: %s", permission)
		}
	}
}

func TestRemoteBindings_RoleEditsCannotWidenButCanRevoke(t *testing.T) {
	r, _, sessions, id, _ := remoteBindingFixture(t)
	createRemoteRole(t, r, "cluster-reader", []string{"cluster:read", "servers:read"})
	path := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
	rr := remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: "cluster-reader", Namespace: "*", Cluster: "remote"})
	if rr.Code != http.StatusCreated {
		t.Fatalf("grant status=%d body=%s", rr.Code, rr.Body)
	}
	for _, permission := range []string{"*", "users:manage", "roles:manage", "config:manage", "cluster:manage"} {
		rr = remoteBindingRequest(t, r, http.MethodPatch, "/roles/cluster-reader", map[string]any{"permissions": []string{"cluster:read", permission}})
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("widen to %s: status=%d body=%s", permission, rr.Code, rr.Body)
		}
		if loadedBindingUser(t, sessions, id).Can("users:manage", false, "", "") {
			t.Fatal("role edit escalated remote reader")
		}
	}
	rr = remoteBindingRequest(t, r, http.MethodDelete, "/roles/cluster-reader", nil)
	if rr.Code != http.StatusConflict {
		t.Fatalf("in-use role deletion status=%d", rr.Code)
	}
	for _, permissions := range [][]string{{"servers:read"}, {}} {
		rr = remoteBindingRequest(t, r, http.MethodPatch, "/roles/cluster-reader", map[string]any{"permissions": permissions})
		if rr.Code != http.StatusOK {
			t.Fatalf("safe permission revoke status=%d body=%s", rr.Code, rr.Body)
		}
		if loadedBindingUser(t, sessions, id).Can("cluster:read", true, "remote", "") {
			t.Fatal("removed inventory permission still effective")
		}
	}
	rr = remoteBindingRequest(t, r, http.MethodDelete, path+"/cluster-reader/*?cluster=remote", nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("empty safe role removal status=%d", rr.Code)
	}
	rr = remoteBindingRequest(t, r, http.MethodPatch, "/roles/cluster-reader", map[string]any{"permissions": []string{"users:manage"}})
	if rr.Code != http.StatusOK {
		t.Fatalf("unbound custom role edit status=%d body=%s", rr.Code, rr.Body)
	}
}

func TestRemoteBindings_ConcurrentRoleChangesCannotEscalate(t *testing.T) {
	for _, action := range []string{"widen", "delete-recreate"} {
		t.Run(action, func(t *testing.T) {
			r, _, sessions, id, _ := remoteBindingFixture(t)
			for iteration := range 8 {
				role := fmt.Sprintf("reader-%d", iteration)
				createRemoteRole(t, r, role, []string{"cluster:read"})
				path := "/users/" + strconv.FormatInt(id, 10) + "/bindings"
				start := make(chan struct{})
				var grant, change *httptest.ResponseRecorder
				var wg sync.WaitGroup
				wg.Add(2)
				go func() {
					defer wg.Done()
					<-start
					grant = remoteBindingRequest(t, r, http.MethodPost, path, addBindingReq{RoleName: role, Namespace: "*", Cluster: "remote"})
				}()
				go func() {
					defer wg.Done()
					<-start
					if action == "widen" {
						change = remoteBindingRequest(t, r, http.MethodPatch, "/roles/"+role, map[string]any{"permissions": []string{"users:manage"}})
					} else {
						change = remoteBindingRequest(t, r, http.MethodDelete, "/roles/"+role, nil)
					}
				}()
				close(start)
				wg.Wait()
				if action == "widen" {
					// A verified assignment rejects an incompatible edit with 400.
					// If it appeared after the editor verified scopes, the edit
					// refuses the newly unverified scope with 403 instead.
					grantWon := grant.Code == http.StatusCreated &&
						(change.Code == http.StatusBadRequest || change.Code == http.StatusForbidden)
					editWon := change.Code == http.StatusOK && grant.Code == http.StatusBadRequest
					if !grantWon && !editWon {
						t.Fatalf("unexpected widening race result: grant=%d %s, edit=%d %s", grant.Code, grant.Body, change.Code, change.Body)
					}
				} else if change.Code == http.StatusNoContent && grant.Code == http.StatusNotFound {
					createRemoteRole(t, r, role, []string{"users:manage"})
				} else if grant.Code != http.StatusCreated || change.Code != http.StatusConflict {
					t.Fatalf("unexpected deletion race result: grant=%d %s, delete=%d %s", grant.Code, grant.Body, change.Code, change.Body)
				}
				if loadedBindingUser(t, sessions, id).Can("users:manage", false, "", "") {
					t.Fatal("concurrent role change escalated supplemental grant")
				}
			}
		})
	}
}
