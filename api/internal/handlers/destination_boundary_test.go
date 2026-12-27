package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestDestinationRoutesRequireBoundRuntime(t *testing.T) {
	k := fakeKubeClient()
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	user := workloadTestActor(t, rt.Store, "credential-writer", "admin")
	r := chi.NewRouter()
	MountDestinations(r, rt.Registry)
	req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), user), "POST", "/servers", nil)
	if serverDestinationsCurrent(req, k, fleetObject("GameServer", scope.DefaultNamespace, "test", ""), nil) {
		t.Fatal("destination admission bypassed the missing runtime")
	}
	for _, broken := range []*access.Runtime{
		nil, {}, {Store: rt.Store}, {Registry: rt.Registry},
		{Registry: rt.Registry, Store: &db.Store{}},
		{Registry: bindingTestRegistry(), Store: rt.Store},
	} {
		for _, tc := range []struct{ method, path string }{
			{"GET", "/backup-destinations"}, {"GET", "/backup-destinations/repo"},
			{"POST", "/backup-destinations"}, {"DELETE", "/backup-destinations/repo"},
		} {
			req := destinationCreate{Name: "repo", URL: "s3:target", Password: "test-password"}
			rr := do(t, testRuntimeSession(broken, user)(r), tc.method, tc.path, req)
			if rr.Code != http.StatusForbidden {
				t.Fatalf("%s %s without a complete runtime returned %d", tc.method, tc.path, rr.Code)
			}
		}
	}
	if got := k.Typed.(*kubefake.Clientset).Actions(); len(got) != 0 {
		t.Fatalf("missing binding reached Kubernetes: %v", got)
	}
}

func TestDestinationRechecksGrantAfterLookup(t *testing.T) {
	k := fakeKubeClient()
	rt := fleetTestRuntime(t, clusterTestRegistry(k))
	seedRole(t, rt.Store, "limited-destination", "destinations:read", "destinations:delete")
	user := workloadTestActor(t, rt.Store, "limited-operator", "limited-destination")
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountDestinations(r, rt.Registry)
	client := k.Typed.(*kubefake.Clientset)
	called := false
	client.PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
		called = true
		if _, err := rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='limited-destination'"); err != nil {
			t.Fatal(err)
		}
		return true, newDestSecret(scope.DefaultNamespace, "archive"), nil
	})
	rr := doWithUser(t, r, "DELETE", "/backup-destinations/archive", nil, user)
	if !called || rr.Code != http.StatusForbidden {
		t.Fatalf("lookup %t, stale destination grant returned %d", called, rr.Code)
	}
	for _, action := range client.Actions() {
		if action.GetVerb() == "delete" {
			t.Fatal("revoked caller deleted the destination")
		}
	}
}

func TestDestinationCredentialsCannotServeAnotherPurpose(t *testing.T) {
	t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", "custom-host")
	k := fakeKubeClient()
	r := mountDestRouter(t, k)
	ctx := t.Context()
	secrets := k.Typed.CoreV1().Secrets(scope.DefaultNamespace)
	put := func(s *corev1.Secret) {
		t.Helper()
		s.StringData["repo"] = "s3:target"
		if _, err := secrets.Create(ctx, s, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for name, mark := range map[string]func(*corev1.Secret){
		"custom-host": nil, "gameplane-sftp-service-token": nil,
		"infrastructure": func(s *corev1.Secret) { s.Labels["gameplane.local/agent-gateway-credentials"] = "true" },
		"console":        func(s *corev1.Secret) { s.Annotations = map[string]string{"gameplane.local/rcon-server-alpha": ""} },
		"access-token":   func(s *corev1.Secret) { s.Type = corev1.SecretTypeServiceAccountToken },
		"owned": func(s *corev1.Secret) {
			s.OwnerReferences = []metav1.OwnerReference{{Kind: "GameServer", Name: "alpha"}}
		},
	} {
		s := newDestSecret(scope.DefaultNamespace, name)
		if mark != nil {
			mark(s)
		}
		put(s)
		if eligibleRepository(s, s.Namespace) {
			t.Fatalf("reserved Secret %q accepted for backup admission", name)
		}
		for _, method := range []string{"GET", "DELETE"} {
			if rr := do(t, r, method, "/backup-destinations/"+name, nil); rr.Code != http.StatusNotFound {
				t.Fatalf("%s %s returned %d", method, name, rr.Code)
			}
		}
		req := destinationCreate{Name: name, Password: "replacement"}
		if rr := do(t, r, "POST", "/backup-destinations", req); rr.Code != http.StatusConflict && rr.Code != http.StatusBadRequest {
			t.Fatalf("credential replacement for %s returned %d", name, rr.Code)
		}
		if got, err := secrets.Get(ctx, name, metav1.GetOptions{}); err != nil || got.StringData["password"] != s.StringData["password"] {
			t.Fatalf("reserved credential %s changed: %v", name, err)
		}
	}
	valid := newDestSecret(scope.DefaultNamespace, "external-repo")
	valid.StringData["password"] = ""
	valid.OwnerReferences = []metav1.OwnerReference{{Kind: "ExternalSecret", Name: "repo-source"}}
	put(valid)
	rr := do(t, r, "GET", "/backup-destinations", nil)
	var list destinationListResp
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || rr.Code != http.StatusOK ||
		len(list.Items) != 1 || list.Items[0].Name != valid.Name || list.Items[0].HasPassword {
		t.Fatalf("unexpected destination list: %d %s", rr.Code, rr.Body)
	}
	body := destinationCreate{Name: "gameplane-agent-ca", URL: "s3:target", Password: "replacement"}
	if rr := do(t, r, "POST", "/backup-destinations", body); rr.Code != http.StatusBadRequest {
		t.Fatalf("reserved destination creation returned %d", rr.Code)
	}
}
