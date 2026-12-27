package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

func TestRegistrationSelectorsOnRealRoutes(t *testing.T) {
	ctx := t.Context()
	store, err := db.Open(ctx, "sqlite", filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err = store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES('registrar')")
	exec("INSERT INTO users(id,username,role) VALUES(39,'alex','registrar')")
	exec("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind) VALUES(39,'registrar','local','*','primary')")
	grant := func(key string, ids ...string) {
		exec("INSERT INTO role_permissions(role_name,permission) VALUES('registrar',?) ON CONFLICT DO NOTHING", key)
		for _, uid := range ids {
			exec("INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES('registrar',?,?)", key, uid)
		}
	}
	west := newCluster("west", map[string]any{"displayName": "West", "kubeconfigSecret": map[string]any{"name": "private-connection"}}, map[string]any{"phase": "Ready", "message": "private-diagnostics"})
	west.SetUID("w1")
	east := newCluster("east", nil, nil)
	east.SetUID("e1")
	management := fakeKubeClientWithClusters(west, east)
	local := clusterActionsClient(t)
	identifyTestCSR(local)
	local.Typed.(*kubefake.Clientset).PrependReactor("get", "certificatesigningrequests", signedCSRReactor)
	if _, err = local.Typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "home"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	reg := kube.NewRegistry("local")
	reg.Set("local", local)
	reg.SetManagement(management)
	app := chi.NewRouter()
	app.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	MountClustersWithSFTP(app, reg, management, "system", true, SFTPClusterMount{Sessions: sessions})
	MountClusterActions(app, local, true, "")
	call := func(method, path string, want int, payload ...any) string {
		t.Helper()
		body := "{}"
		if len(payload) == 1 {
			raw, err := json.Marshal(payload[0])
			if err != nil {
				t.Fatal(err)
			}
			body = string(raw)
		}
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, &auth.User{ID: 39, Username: "alex", Role: "registrar"}), method, path, strings.NewReader(body))
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w.Body.String()
	}
	grant("cluster:registrations:read", "w1", "home")
	grant("cluster:configureGateway", "e1")
	grant("cluster:joinNode", "home")
	grant("cluster:register")
	if call("GET", "/clusters/east/sftp", 404) != call("GET", "/clusters/missing/sftp", 404) ||
		call("POST", "/clusters/east/sftp-token", 404) != call("POST", "/clusters/missing/sftp-token", 404) {
		t.Fatal("SFTP exposed a hidden registration")
	}
	exec("INSERT INTO roles(name) VALUES('service-operator')")
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('service-operator','sftp:tokens:read')")
	exec(`INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid)
		VALUES (39,'service-operator','west','*','workload','w1')`)
	if got := call("GET", "/clusters/west/sftp", 200); strings.Contains(got, "address") || !strings.Contains(got, `"viewTokens":true`) {
		t.Fatalf("SFTP token-only projection: %s", got)
	}
	call("POST", "/clusters/west/sftp-token", 403)
	call("PUT", "/clusters/west/sftp", 403)
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('service-operator','sftp:tokens:issue')")
	var issued sftpTokenCreated
	if err := json.Unmarshal([]byte(call("POST", "/clusters/west/sftp-token", 201)), &issued); err != nil || issued.ID <= 0 || issued.Token == "" {
		t.Fatalf("service token was not issued: %v", err)
	}
	call("DELETE", "/clusters/west/sftp-token/"+idPath(issued.ID), 403)
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('service-operator','sftp:tokens:revoke')")
	call("DELETE", "/clusters/west/sftp-token/"+idPath(issued.ID), 204)
	exec("INSERT INTO member_account_invitations(user_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES(39,'','','','',0)")
	call("GET", "/clusters/west/sftp", 404)
	call("POST", "/cluster/nodes:join", 404)
	exec("DELETE FROM member_account_invitations WHERE user_id=39")
	exec("UPDATE users SET suspended=1 WHERE id=39")
	call("GET", "/clusters/west/sftp", 404)
	call("POST", "/cluster/nodes:join", 404)
	exec("UPDATE users SET suspended=0 WHERE id=39")
	body := call("GET", "/clusters", 200)
	if !strings.Contains(body, "West") || !strings.Contains(body, `"kubeconfig":true`) || strings.Contains(body, "east") || strings.Contains(body, "private-") || strings.Contains(body, "controlPlaneNamespace") {
		t.Fatalf("registration projection: %s", body)
	}
	if strings.Count(body, `"clusterOps":true`) != 1 {
		t.Fatalf("expected one local credential capability without health access: %s", body)
	}
	call("POST", "/cluster/nodes:join", 200)
	call("POST", "/cluster/kubeconfig", 403)
	grant("cluster:issueKubeconfig", "w1")
	call("POST", "/cluster/kubeconfig", 403)
	grant("cluster:issueKubeconfig", "home")
	if !strings.Contains(call("POST", "/cluster/kubeconfig", 200), "client-certificate-data:") {
		t.Fatal("authorized issuer did not return a kubeconfig")
	}
	exec("DELETE FROM workload_permission_targets WHERE role_name='registrar' AND permission='cluster:issueKubeconfig' AND target_uid='home'")
	call("POST", "/cluster/kubeconfig", 403)
	exec("DELETE FROM workload_permission_targets WHERE role_name='registrar' AND permission='cluster:joinNode' AND target_uid='home'")
	call("POST", "/cluster/nodes:join", 403)
	if strings.Contains(call("GET", "/clusters", 200), `"clusterOps"`) {
		t.Fatal("issuer capability survived lost duties")
	}
	if strings.Contains(call("GET", "/clusters", 200), `"canRegister":true`) {
		t.Fatal("collection registration was enabled without the collection view")
	}
	call("POST", "/cluster/nodes:join?cluster=west", 501)
	call("POST", "/clusters", 403)
	call("PUT", "/clusters/east/gateway", 404)
	call("DELETE", "/clusters/west/gateway", 403)
	call("PUT", "/clusters/west/kubeconfig", 403)
	call("DELETE", "/clusters/west", 403)
	grant("cluster:configureGateway", "w1")
	call("PUT", "/clusters/west/gateway", 204, gatewayCertificateRequest(t))
	call("DELETE", "/clusters/west/gateway", 204)
	grant("cluster:replaceKubeconfig", "w1")
	call("PUT", "/clusters/west/kubeconfig", 400) // the credential handler now validates its body
	grant("cluster:remove", "w1")
	call("DELETE", "/clusters/west", 204)
	west.SetUID("w2")
	if _, err = management.Clusters().Create(ctx, west, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/clusters/west/kubeconfig", 404)
	call("DELETE", "/clusters/west", 404)
	call("GET", "/clusters/west/sftp", 404)
	call("POST", "/clusters/west/sftp-token", 404)
	if strings.Contains(call("GET", "/clusters", 200), "West") {
		t.Fatal("name reuse retained exact registration view")
	}
	grant("cluster:registrations:read", rbac.RegistrationCollection)
	call("POST", "/clusters", 400) // authorized on the collection, malformed initial connection
	if !strings.Contains(call("GET", "/clusters", 200), "West") {
		t.Fatal("collection view missed replacement")
	}
	call("PUT", "/clusters/west/kubeconfig", 403)
	call("PUT", "/clusters/west/gateway", 403)
	call("DELETE", "/clusters/west", 403)
}

func TestRegistrationDispatchRechecksBrowserAndCurrentAuthority(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	actor := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	ctx := t.Context()
	rt := &access.Runtime{Registry: reg, Store: store}
	if rbac.RegistrationMatches(ctx, "remote", "remote-generation", "cluster:remove") ||
		rbac.RegistrationMatches(access.WithRuntime(ctx, rt), "remote", "remote-generation", "cluster:remove") {
		t.Fatal("a runtime request accepted an unpinned registration")
	}
	for _, tc := range []struct{ method, path, name, uid, key string }{
		{"POST", "/clusters", "", rbac.RegistrationCollection, "cluster:register"},
		{"DELETE", "/clusters/remote", "remote", "remote-generation", "cluster:remove"},
		{"POST", "/cluster/kubeconfig", "local", "local-generation", "cluster:issueKubeconfig"},
	} {
		cookie, csrf, err := sessions.Create(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		handler := sessions.Authenticate(rbac.MiddlewareWithServerAccess(rt, nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !rbac.RegistrationMatches(r.Context(), tc.name, tc.uid, tc.key) ||
				rbac.RegistrationMatches(r.Context(), tc.name, "replacement", tc.key) ||
				rbac.RegistrationMatches(r.Context(), "different", tc.uid, tc.key) ||
				rbac.RegistrationMatches(r.Context(), tc.name, tc.uid, "cluster:joinNode") ||
				rbac.RegistrationMatches(access.WithRuntime(r.Context(), &access.Runtime{Store: store, Registry: bindingTestRegistry()}), tc.name, tc.uid, tc.key) {
				t.Fatalf("missing registration pin on %s", tc.path)
			}
			if err := sessions.DeleteForUser(r.Context(), actor); err != nil {
				t.Fatal(err)
			}
			if rbac.RegistrationMatches(r.Context(), tc.name, tc.uid, tc.key) {
				t.Fatalf("revoked session accepted on %s", tc.path)
			}
			w.WriteHeader(http.StatusNoContent)
		})))
		req := httptest.NewRequestWithContext(ctx, tc.method, tc.path, nil)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("registration dispatch %s: %d %s", tc.path, rec.Code, rec.Body)
		}
	}
	readOnly, err := rbac.ReadRegistrationPolicy(auth.WithMCPToken(ctx, 4), store.DB, actor)
	if err != nil || !readOnly.Allows("cluster:registrations:read", "remote-generation") ||
		readOnly.Allows("cluster:register", rbac.RegistrationCollection) || readOnly.Allows("cluster:remove", "remote-generation") {
		t.Fatalf("read-only MCP policy: %v", err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE roles SET builtin=2 WHERE name='admin'"); err != nil {
		t.Fatal(err)
	}
	p, err := rbac.ReadRegistrationPolicy(ctx, store.DB, actor)
	if err != nil || p.Allows("cluster:joinNode", "local-generation") {
		t.Fatalf("invalid wildcard marker accepted: %v", err)
	}
}

func TestRegistrationChoicesExcludeInvalidGenerations(t *testing.T) {
	store, reg := newTestStore(t), bindingTestRegistry()
	user := &auth.User{ID: bindingTestAdmin(t, store)}
	current := newCluster("remote", nil, nil)
	current.SetUID("live")
	missing := newCluster("unknown", nil, nil)
	reserved := newCluster("local", nil, nil)
	reserved.SetUID("alias")
	wrongScope := newCluster("wrong-scope", nil, nil)
	wrongScope.SetNamespace("other")
	wrongScope.SetUID("wrong")
	deleting := newCluster("deleting", nil, nil)
	deleting.SetUID("terminating")
	now := metav1.Now()
	deleting.SetDeletionTimestamp(&now)
	reg.SetManagement(fakeKubeClientWithClusters(current, missing, reserved, wrongScope, deleting))
	got, err := registrationTargetOptions(t.Context(), store.DB, reg, user, "cluster:remove")
	if err != nil || len(got) != 2 || got[0].ID != rbac.RegistrationCollection || got[1].ID != "live" {
		t.Fatalf("registration choices: %+v %v", got, err)
	}
}

func TestSFTPRegistrationWritesRecheckAfterAdmission(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	actor := bindingTestAdmin(t, store)
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	token, _, err := sessions.CreateSFTPServiceToken(ctx, "remote")
	if err != nil {
		t.Fatal(err)
	}
	app := chi.NewRouter()
	app.Use(sessions.Authenticate)
	app.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	admitted := 0
	app.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			admitted++
			if err := sessions.DeleteForUser(r.Context(), actor); err != nil {
				t.Fatal(err)
			}
			next.ServeHTTP(w, r)
		})
	})
	MountClustersWithSFTP(app, reg, reg.Management(), "system", false, SFTPClusterMount{Sessions: sessions})
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/clusters/remote/sftp", `{"address":"files.example.org","hostKeyFingerprint":"` + sftpClusterTestFP + `"}`},
		{"POST", "/clusters/remote/sftp-token", ""},
		{"DELETE", "/clusters/remote/sftp-token/" + idPath(token.ID), ""},
	} {
		cookie, csrf, err := sessions.Create(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, tc.method, tc.path, strings.NewReader(tc.body))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("SFTP management %s: %d %s", tc.path, rec.Code, rec.Body)
		}
	}
	if admitted != 3 {
		t.Fatalf("expected all requests to reach SFTP routes, got %d", admitted)
	}
	if _, found, err := sessions.GetSFTPClusterEndpoint(ctx, "remote"); err != nil || found {
		t.Fatalf("stored endpoint after revoked session: %v", err)
	}
	got, err := sessions.ListSFTPServiceTokens(ctx, "remote")
	if err != nil || len(got) != 1 || got[0].ID != token.ID || got[0].RevokedAt != nil {
		t.Fatalf("service token changed after session revocation: %+v %v", got, err)
	}
}
