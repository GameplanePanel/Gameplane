package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/controlplane"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

const standaloneTestNamespace = "gameplane-system"
const standaloneTestKubeconfig = `apiVersion: v1
kind: Config
clusters:
- name: remote
  cluster:
    server: https://remote.example.invalid:6443
contexts:
- name: remote
  context:
    cluster: remote
    user: panel
current-context: remote
users:
- name: panel
  user:
    token: secret-standalone-registration-token
`

func standaloneHandlerStore(t *testing.T) (*db.Store, *kube.Client, *kube.Registry, string) {
	t.Helper()
	dir := t.TempDir()
	store, err := db.Open(t.Context(), "sqlite", filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "credentials.key")
	home, err := controlplane.New(t.Context(), store, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	reg := kube.NewRegistry("local")
	reg.SetManagement(home)
	return store, home, reg, keyPath
}

func standaloneClustersRouter(t *testing.T, store *db.Store, home *kube.Client, reg *kube.Registry) http.Handler {
	t.Helper()
	r := liveClusterTestRouter(t, reg, store)
	MountClusters(r, reg, home, standaloneTestNamespace)
	return r
}

func assertManagementCiphertext(t *testing.T, store *db.Store, name string, sensitive ...string) {
	t.Helper()
	var payload string
	if err := store.DB.QueryRowContext(t.Context(), `SELECT payload FROM management_objects WHERE kind = 'secrets' AND namespace = ? AND name = ?`, standaloneTestNamespace, name).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if json.Valid([]byte(payload)) {
		t.Fatal("credential stored as plaintext JSON")
	}
	for _, value := range sensitive {
		if strings.Contains(payload, value) || strings.Contains(payload, base64.StdEncoding.EncodeToString([]byte(value))) {
			t.Fatal("credential content stored without encryption")
		}
	}
}

func TestStandaloneClusterHTTPRegistrationPersistsEncryptedAndDeletesCleanly(t *testing.T) {
	store, home, reg, keyPath := standaloneHandlerStore(t)
	router := standaloneClustersRouter(t, store, home, reg)
	empty := doClusters(t, router, http.MethodGet, "/clusters/", nil)
	var collection clustersListResp
	if empty.Code != http.StatusOK || json.Unmarshal(empty.Body.Bytes(), &collection) != nil ||
		collection.Items == nil || len(collection.Items) != 0 || !collection.CanRegister {
		t.Fatalf("new standalone discovery: %d %s", empty.Code, empty.Body)
	}
	created := doClusters(t, router, http.MethodPost, "/clusters/", clusterCreateReq{Name: "remote", DisplayName: "Remote cluster", Kubeconfig: standaloneTestKubeconfig})
	if created.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", created.Code, created.Body)
	}
	if strings.Contains(created.Body.String(), "secret-standalone") || strings.Contains(created.Body.String(), "kubeconfig") {
		t.Fatal("registration response exposed credentials")
	}
	assertManagementCiphertext(t, store, clusterKubeconfigSecretName("remote"), standaloneTestKubeconfig, "secret-standalone-registration-token")
	first, err := home.Clusters().Get(t.Context(), "remote", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	home, err = controlplane.New(t.Context(), store, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	reg = kube.NewRegistry("local")
	reg.SetManagement(home)
	router = standaloneClustersRouter(t, store, home, reg)
	stored, err := home.Secrets(standaloneTestNamespace).Get(t.Context(), clusterKubeconfigSecretName("remote"), metav1.GetOptions{})
	if err != nil || string(stored.Data["kubeconfig"]) != standaloneTestKubeconfig {
		t.Fatalf("reopened credential: %v", err)
	}
	registration, err := home.Clusters().Get(t.Context(), "remote", metav1.GetOptions{})
	if err != nil || registration.GetUID() != first.GetUID() {
		t.Fatalf("reopened registration identity: %v", err)
	}
	listed := doClusters(t, router, http.MethodGet, "/clusters/", nil)
	if listed.Code != http.StatusOK {
		t.Fatalf("list: %d %s", listed.Code, listed.Body)
	}
	var out clustersListResp
	dec := json.NewDecoder(bytes.NewReader(listed.Body.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Items) != 1 || out.Items[0].Name != "remote" || out.Items[0].DisplayName != "Remote cluster" {
		t.Fatalf("unexpected discovery: %+v", out.Items)
	}
	// Registration readers get presence booleans. The credential itself,
	// the Secret reference and the remote endpoint remain private.
	if p := out.Items[0].Credentials; p == nil || !p.Kubeconfig || p.Gateway {
		t.Fatalf("unexpected credential presence: %+v", p)
	}
	for _, forbidden := range []string{"secret-standalone", clusterKubeconfigSecretName("remote"), "remote.example.invalid",
		base64.StdEncoding.EncodeToString([]byte(standaloneTestKubeconfig)), `"name":"local"`} {
		if strings.Contains(listed.Body.String(), forbidden) {
			t.Fatalf("discovery leaked %q", forbidden)
		}
	}
	if reg.Default() != nil || home.Typed != nil || home.Dynamic != nil {
		t.Fatal("management backend became a workload cluster")
	}
	deleted := doClusters(t, router, http.MethodDelete, "/clusters/remote", nil)
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body)
	}
	if _, err := home.Clusters().Get(t.Context(), "remote", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("registration survived delete: %v", err)
	}
	if _, err := home.Secrets(standaloneTestNamespace).Get(t.Context(), clusterKubeconfigSecretName("remote"), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("kubeconfig survived delete: %v", err)
	}
}

func TestStandaloneRegistrationRejectsRemoteOnlyWorkloadPermissions(t *testing.T) {
	for _, permission := range []string{"servers:write", "cluster:read"} {
		t.Run(permission, func(t *testing.T) {
			store, home, reg, _ := standaloneHandlerStore(t)
			router := standaloneClustersRouter(t, store, home, reg)
			created := doClusters(t, router, http.MethodPost, "/clusters/", clusterCreateReq{Name: "remote", Kubeconfig: standaloneTestKubeconfig})
			if created.Code != http.StatusCreated {
				t.Fatalf("fixture registration: %d %s", created.Code, created.Body)
			}
			user := &auth.User{Perms: map[string]map[string]map[string]struct{}{"remote": {"*": {permission: {}}}}}
			for _, request := range []struct{ method, path string }{
				{http.MethodPost, "/clusters/?cluster=remote"},
				{http.MethodDelete, "/clusters/remote?cluster=remote"},
				{http.MethodPut, "/clusters/remote/kubeconfig?cluster=remote"},
				{http.MethodPut, "/clusters/remote/gateway?cluster=remote"},
				{http.MethodDelete, "/clusters/remote/gateway?cluster=remote"},
			} {
				// Intentionally invalid mutation body: authorization must run first.
				req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), user), request.method, request.path, bytes.NewBufferString(`{}`))
				rr := httptest.NewRecorder()
				router.ServeHTTP(rr, req)
				want := http.StatusNotFound
				if request.method == http.MethodPost {
					want = http.StatusForbidden
				}
				if rr.Code != want {
					t.Errorf("remote-only %s allowed %s %s: %d %s", permission, request.method, request.path, rr.Code, rr.Body)
				}
			}
			if _, err := home.Clusters().Get(t.Context(), "remote", metav1.GetOptions{}); err != nil {
				t.Fatalf("denied mutation changed registration: %v", err)
			}
		})
	}
}

func TestStandaloneCredentialCleanupDoesNotDeleteConcurrentReplacement(t *testing.T) {
	for _, feature := range []string{clusterGatewayLabel, kube.ClusterKubeconfigLabel} {
		t.Run(feature, func(t *testing.T) {
			store, home, reg, _ := standaloneHandlerStore(t)
			router := standaloneClustersRouter(t, store, home, reg)
			created := doClusters(t, router, http.MethodPost, "/clusters", clusterCreateReq{Name: "remote", Kubeconfig: standaloneTestKubeconfig})
			if created.Code != http.StatusCreated {
				t.Fatalf("register: %d %s", created.Code, created.Body)
			}
			name := clusterKubeconfigSecretName("remote")
			if feature == clusterGatewayLabel {
				configured := doClusters(t, router, http.MethodPut, "/clusters/remote/gateway", gatewayCertificateRequest(t))
				if configured.Code != http.StatusNoContent {
					t.Fatalf("configure gateway: %d %s", configured.Code, configured.Body)
				}
				registration, err := home.Clusters().Get(t.Context(), "remote", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				name = gatewayCredentialName(registration)
			}
			probe := observeCredentialDeletion(t, home, name)
			original, err := probe.Get(t.Context(), name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			probe.before = func(ctx context.Context) error {
				if err := probe.SecretStore.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
					return err
				}
				_, err := probe.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}, StringData: map[string]string{"owner": "external-replacement"}}, metav1.CreateOptions{})
				return err
			}
			deleted := doClusters(t, router, http.MethodDelete, "/clusters/remote", nil)
			if deleted.Code != http.StatusNoContent {
				t.Fatalf("remove registration: %d %s", deleted.Code, deleted.Body)
			}
			probe.assertPinned(t, original)
			if !apierrors.IsConflict(probe.result) {
				t.Fatalf("cleanup did not reject replaced credential: %v", probe.result)
			}
			replacement, err := probe.Get(t.Context(), name, metav1.GetOptions{})
			if err != nil || replacement.UID == original.UID || string(replacement.Data["owner"]) != "external-replacement" {
				t.Fatalf("failed to preserve replacement: %v", err)
			}
		})
	}
}
