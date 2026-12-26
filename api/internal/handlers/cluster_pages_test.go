package handlers

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type testRegistrationPages struct {
	kube.ClusterStore
	scenario string
}

func (s testRegistrationPages) List(ctx context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	result := &unstructured.UnstructuredList{}
	result.SetResourceVersion("7")
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const secretName = "cluster-candidate-kubeconfig"
	switch opts.Continue {
	case "":
		result.Items = []unstructured.Unstructured{*newCluster("alpha", nil, nil)}
		result.SetContinue("page2")
	case "page2":
		result.SetContinue("page3")
	case "page3":
		switch s.scenario {
		case "missing-page":
			return nil, apierrors.NewNotFound(kube.GVRCluster.GroupResource(), "")
		case "truncated":
			count := int64(1)
			result.SetRemainingItemCount(&count)
		case "cycle":
			result.SetContinue("page2")
		case "changed":
			result.SetResourceVersion("8")
		case "duplicate":
			result.Items = []unstructured.Unstructured{*newCluster("alpha", nil, nil)}
		case "complete":
			ref := map[string]any{"name": secretName}
			row := newCluster("beta", map[string]any{"kubeconfigSecret": ref}, nil)
			result.Items = []unstructured.Unstructured{*row}
		}
	}
	for i := range result.Items {
		testObjectIdentity(&result.Items[i])
	}
	return result, nil
}

func TestRegistrationDiscoveryAndCredentialCleanupRequireCompleteInventory(t *testing.T) {
	for _, scenario := range []string{"complete", "truncated", "changed", "cycle", "duplicate", "missing-page"} {
		t.Run(scenario, func(t *testing.T) {
			home := fakeKubeClientWithClusters()
			home.ClusterStore = testRegistrationPages{home.Clusters(), scenario}
			h := clustersHandler{k: home, reg: clusterTestRegistry(home), namespace: "gameplane-system"}
			ctx := access.WithRuntime(t.Context(), &access.Runtime{Registry: h.reg, Store: newTestStore(t)})
			const secretName = "cluster-candidate-kubeconfig"
			createClusterTestSecret(t, home, secretName, map[string]string{kube.ClusterKubeconfigLabel: "true"})
			if h.credentialDetached(ctx, "candidate", secretName) {
				t.Fatal("in-use or unverified credential classified as detached")
			}
			if allowed, err := h.checkRegistrationCredential(ctx, "candidate", secretName, true); allowed || (err == nil && scenario != "complete") {
				t.Fatalf("registration allowed=%t error=%v", allowed, err)
			}
			secret, err := clusterKubeconfigSecret(ctx, home, h.namespace, "candidate", secretName)
			if err != nil {
				t.Fatal(err)
			}
			if h.cleanupKubeconfigCredential(ctx, "candidate", secret) {
				t.Fatal("unguarded credential deletion")
			}
			if _, err := home.Secrets(h.namespace).Get(t.Context(), secretName, metav1.GetOptions{}); err != nil {
				t.Fatal(err)
			}
			rec := doClusters(t, mountClustersRouter(t, home, h.reg), http.MethodGet, "/clusters/", nil)
			body := rec.Body.String()
			if scenario == "complete" {
				if rec.Code != 200 || !strings.Contains(body, "alpha") || !strings.Contains(body, "beta") {
					t.Fatalf("paged discovery %d %s", rec.Code, body)
				}
			} else if rec.Code < 400 || strings.Contains(body, "alpha") || strings.Contains(body, "beta") {
				t.Fatalf("partial discovery returned %d %s", rec.Code, body)
			}
		})
	}
}
