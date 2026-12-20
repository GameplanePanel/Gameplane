//go:build envtest

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func pairedDispatchEnv(t *testing.T, name string) *secAuditEnv {
	t.Helper()
	env := secAuditSetup(t, kubeC)
	cluster := newCluster(name, map[string]any{"kubeconfigSecret": map[string]any{"name": "other-kubeconfig"}}, nil)
	created, err := kubeC.Clusters().Create(t.Context(), cluster, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = kubeC.Clusters().Delete(context.Background(), created.GetName(), metav1.DeleteOptions{Preconditions: objectDeletePreconditions(created)})
	})
	other := fakeKubeClient()
	seedWorkloadNamespaces(t, other, created.GetName())
	env.registry.SetWithUID(created.GetName(), created.GetUID(), other)
	return env
}

// TestResources_ClusterDispatch_Isolation proves the "one apiserver" landmine
// doesn't apply: a GameServer created against the envtest ("local") cluster
// is visible with no `?cluster=` param and with `?cluster=local` (backward
// compatible default), is NOT visible on the empty fake "other" cluster
// (objects never leak across clusters), and an unregistered `?cluster=ghost`
// is rejected with 400 rather than 500 or a silent 200.
func TestResources_ClusterDispatch_Isolation(t *testing.T) {
	env := pairedDispatchEnv(t, "other")
	r, admin, _, _ := workloadEnvRoutes(t, env)
	name := uniqueResourceName("disp")
	body := map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": "minecraft"},
		},
	}

	resp := doWithUser(t, r, http.MethodPost, "/servers", body, admin)
	if resp.Code != http.StatusCreated {
		t.Fatalf("POST /servers status = %d, want 201; body=%s", resp.Code, resp.Body)
	}

	t.Run("no cluster param lists it (default local)", func(t *testing.T) {
		if !listContains(t, r, admin, "/servers", name) {
			t.Errorf("GET /servers did not include %q", name)
		}
	})

	t.Run("cluster=local lists it", func(t *testing.T) {
		if !listContains(t, r, admin, "/servers?cluster=local", name) {
			t.Errorf("GET /servers?cluster=local did not include %q", name)
		}
	})

	t.Run("cluster=other is empty — no cross-cluster leak", func(t *testing.T) {
		if listContains(t, r, admin, "/servers?cluster=other", name) {
			t.Errorf("GET /servers?cluster=other unexpectedly included %q — cross-cluster leak", name)
		}
	})

	t.Run("cluster=ghost is rejected with 400", func(t *testing.T) {
		resp := doWithUser(t, r, http.MethodGet, "/servers?cluster=ghost", nil, admin)
		if resp.Code != http.StatusBadRequest {
			t.Fatalf("GET /servers?cluster=ghost status = %d, want 400; body=%s", resp.Code, resp.Body)
		}
	})
}

// listContains GETs path and reports whether the decoded list's items
// contain an object named name.
func listContains(t *testing.T, r http.Handler, admin *auth.User, path, name string) bool {
	t.Helper()
	resp := doWithUser(t, r, http.MethodGet, path, nil, admin)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200; body=%s", path, resp.Code, resp.Body)
	}
	var raw map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	items, _ := raw["items"].([]any)
	for _, it := range items {
		obj, _ := it.(map[string]any)
		md, _ := obj["metadata"].(map[string]any)
		if md["name"] == name {
			return true
		}
	}
	return false
}
