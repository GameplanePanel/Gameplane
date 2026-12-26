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
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"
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

// Observe the real cleanup boundary without changing the kind of
// registration store. Supplying a ClusterStore selects standalone mode.
type credentialDeleteProbe struct {
	kube.SecretStore
	target        string
	before        func(context.Context) error
	calls         int
	bounded       bool
	preconditions *metav1.Preconditions
	result        error
}

func (s *credentialDeleteProbe) Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error {
	if name != s.target {
		return s.SecretStore.Delete(ctx, name, opts)
	}
	s.calls++
	_, deadline := ctx.Deadline()
	s.bounded = deadline && ctx.Err() == nil
	s.preconditions = opts.Preconditions
	if s.before != nil {
		if err := s.before(ctx); err != nil {
			return err
		}
	}
	s.result = s.SecretStore.Delete(ctx, name, opts)
	return s.result
}

func observeCredentialDeletion(t *testing.T, home *kube.Client, name string) *credentialDeleteProbe {
	t.Helper()
	probe := &credentialDeleteProbe{SecretStore: home.Secrets(standaloneTestNamespace), target: name}
	home.SecretStore = func(ns string) kube.SecretStore {
		if ns != standaloneTestNamespace {
			t.Fatalf("unexpected credential namespace %q", ns)
		}
		return probe
	}
	return probe
}

func (s *credentialDeleteProbe) assertPinned(t *testing.T, original *corev1.Secret) {
	t.Helper()
	p := s.preconditions
	if s.calls != 1 || !s.bounded || !identifiedCredential(original, standaloneTestNamespace, s.target) ||
		p == nil || p.UID == nil || *p.UID != original.UID || p.ResourceVersion == nil || *p.ResourceVersion != original.ResourceVersion {
		t.Fatalf("unverified cleanup of %s: calls=%d bounded=%t conditions=%+v", s.target, s.calls, s.bounded, p)
	}
}

func TestKubernetesRegistrationCancellationUsesIndependentCleanupContext(t *testing.T) {
	for _, stage := range []string{"before commit", "after commit"} {
		t.Run(stage, func(t *testing.T) {
			home := fakeKubeClientWithClusters()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			probe := observeCredentialDeletion(t, home, clusterKubeconfigSecretName("remote"))
			dyn := home.Dynamic.(*dynamicfake.FakeDynamicClient)
			var issued *corev1.Secret
			dyn.PrependReactor("create", kube.GVRCluster.Resource, func(action ktesting.Action) (bool, runtime.Object, error) {
				var err error
				issued, err = probe.Get(ctx, probe.target, metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				// A timeout after the server committed the CR is ambiguous.
				// Cleanup must detect the live reference and preserve its Secret.
				if stage == "after commit" {
					created := action.(ktesting.CreateAction).GetObject().(*unstructured.Unstructured).DeepCopy()
					testObjectIdentity(created)
					if err := dyn.Tracker().Create(kube.GVRCluster, created, ""); err != nil {
						t.Fatal(err)
					}
				}
				cancel()
				return true, nil, context.Canceled
			})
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
			if ctx.Err() == nil || issued == nil || rec.Code < 400 {
				t.Fatalf("registration did not fail at cancellation: HTTP %d", rec.Code)
			}
			secret, err := probe.Get(t.Context(), probe.target, metav1.GetOptions{})
			if stage == "after commit" {
				if err != nil || probe.calls != 0 || secret.UID != issued.UID {
					t.Fatalf("failed to preserve a live credential: calls=%d err=%v", probe.calls, err)
				}
				return
			}
			probe.assertPinned(t, issued)
			if probe.result != nil || !apierrors.IsNotFound(err) {
				t.Fatalf("cancelled registration stranded a credential: delete=%v read=%v", probe.result, err)
			}
		})
	}
}
