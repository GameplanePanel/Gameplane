package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestRegistrationCannotPopulateAnotherClustersMissingCredential(t *testing.T) {
	for _, backend := range []string{"kubernetes", "standalone"} {
		for _, ref := range []string{"kubeconfig", "gateway", "independent"} {
			t.Run(backend+"/"+ref, func(t *testing.T) {
				var f *registrationDispatch
				if backend == "standalone" {
					store, _, reg, _ := standaloneHandlerStore(t)
					f = mountedRegistration(t, store, reg)
				} else {
					f = kubernetesRegistration(t)
				}
				const private = "unrelated-private-registration"
				name := clusterKubeconfigSecretName("candidate")
				spec := map[string]any{"kubeconfigSecret": map[string]any{"name": "independent-secret"}}
				switch ref {
				case "kubeconfig":
					spec["kubeconfigSecret"] = map[string]any{"name": name}
				case "gateway":
					spec["agentGateway"] = map[string]any{"tlsSecretRef": map[string]any{"name": name}}
				}
				ctx := t.Context()
				existing, err := f.home.Clusters().Create(ctx, newCluster(private, spec, nil), metav1.CreateOptions{})
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(clusterCreateReq{Name: "candidate", Kubeconfig: standaloneTestKubeconfig})
				if err != nil {
					t.Fatal(err)
				}
				rec := f.request(t, http.MethodPost, "/clusters", string(raw))
				if strings.Contains(rec.Body.String(), private) || strings.Contains(rec.Body.String(), name) || strings.Contains(rec.Body.String(), "secret-standalone-registration-token") {
					t.Fatal("private credential or registration data returned")
				}
				after, err := f.home.Clusters().Get(ctx, private, metav1.GetOptions{})
				if err != nil || after.GetUID() != existing.GetUID() || after.GetResourceVersion() != existing.GetResourceVersion() {
					t.Fatalf("changed the other registration: %v", err)
				}
				_, readSecret := f.home.Secrets(standaloneTestNamespace).Get(ctx, name, metav1.GetOptions{})
				_, readCluster := f.home.Clusters().Get(ctx, "candidate", metav1.GetOptions{})
				if ref == "independent" {
					if rec.Code != http.StatusCreated || readSecret != nil || readCluster != nil {
						t.Fatalf("independent registration got %d, secret=%v cluster=%v", rec.Code, readSecret, readCluster)
					}
				} else if rec.Code != http.StatusConflict || !apierrors.IsNotFound(readSecret) || !apierrors.IsNotFound(readCluster) {
					t.Fatalf("occupied reference got %d, secret=%v cluster=%v", rec.Code, readSecret, readCluster)
				}
			})
		}
	}
}

func TestStandaloneRegistrationRecoversOwnedMatchingOrphanThroughRoute(t *testing.T) {
	store, home, reg, _ := standaloneHandlerStore(t)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: clusterKubeconfigSecretName("remote"), Labels: map[string]string{kube.ClusterKubeconfigLabel: "true", ManagedByLabel: managedByValue}}, Data: map[string][]byte{"kubeconfig": []byte(standaloneTestKubeconfig)}}
	created, err := home.Secrets(standaloneTestNamespace).Create(t.Context(), secret, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rr := doClusters(t, standaloneClustersRouter(t, store, home, reg), http.MethodPost, "/clusters/", clusterCreateReq{Name: "remote", Kubeconfig: standaloneTestKubeconfig})
	if rr.Code != http.StatusCreated {
		t.Fatalf("retry must recover the orphan: %d %s", rr.Code, rr.Body)
	}
	current, err := home.Secrets(standaloneTestNamespace).Get(t.Context(), secret.Name, metav1.GetOptions{})
	if err != nil || current.UID != created.UID || current.ResourceVersion != created.ResourceVersion {
		t.Fatal("retry changed the legacy credential identity")
	}
	assertManagementCiphertext(t, store, secret.Name, standaloneTestKubeconfig)
}

type cancelledRegistrationStore struct {
	kube.ClusterStore
	cancel context.CancelFunc
}

func (s cancelledRegistrationStore) Create(context.Context, *unstructured.Unstructured, metav1.CreateOptions, ...string) (*unstructured.Unstructured, error) {
	s.cancel()
	return nil, context.Canceled
}

func TestKubernetesRegistrationCancellationUsesIndependentCleanupContext(t *testing.T) {
	home := fakeKubeClientWithClusters()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	home.ClusterStore = cancelledRegistrationStore{ClusterStore: home.Clusters(), cancel: cancel}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "cluster-remote-kubeconfig", Labels: map[string]string{kube.ClusterKubeconfigLabel: "true"}}, Data: map[string][]byte{"kubeconfig": []byte(standaloneTestKubeconfig)}}
	reg := clusterTestRegistry(home)
	router := liveClusterTestRouter(t, reg, nil)
	MountClusters(router, reg, home, standaloneTestNamespace)
	body, err := json.Marshal(clusterCreateReq{Name: "remote", Kubeconfig: standaloneTestKubeconfig})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(auth.WithUser(ctx, testAdminUser()), http.MethodPost, "/clusters", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if ctx.Err() == nil || rec.Code == http.StatusCreated {
		t.Fatal("registration did not reach the cancellation boundary")
	}
	if _, err := home.Secrets(standaloneTestNamespace).Get(t.Context(), secret.Name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("cancelled Kubernetes registration stranded a credential: %v", err)
	}
}
