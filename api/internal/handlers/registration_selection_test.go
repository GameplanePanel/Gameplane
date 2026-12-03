package handlers

import (
	"encoding/json"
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
	local.Typed.(*kubefake.Clientset).PrependReactor("get", "certificatesigningrequests", signedCSRReactor)
	if _, err = local.Typed.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: metav1.NamespaceSystem, UID: "home"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	reg := kube.NewRegistry("local")
	reg.Set("local", local)
	reg.SetManagement(management)
	app := chi.NewRouter()
	app.Use(rbac.MiddlewareWithServerAccess(&access.Runtime{Registry: reg, Store: store}, nil))
	MountClusters(app, reg, management, "system")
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
	body := call("GET", "/clusters", 200)
	if !strings.Contains(body, "West") || !strings.Contains(body, `"kubeconfig":true`) || strings.Contains(body, "east") || strings.Contains(body, "private-") || strings.Contains(body, "controlPlaneNamespace") {
		t.Fatalf("registration projection: %s", body)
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
