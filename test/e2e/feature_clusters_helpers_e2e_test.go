//go:build e2e

// Shared helpers of the multi-cluster feature tests. They need the second kind
// cluster of the e2e-multicluster setup; a missing one fails the test.
package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

const featureClustersNS = "gameplane-games"

func featureClustersEnvB(t *testing.T) *Env {
	t.Helper()
	remote, err := newEnvForContext("kind-" + clusterBKindName())
	if err != nil {
		t.Fatalf("required second cluster configuration: %v", err)
	}
	if err := remote.ensureCluster(); err != nil {
		t.Fatalf("required second cluster is unavailable: %v", err)
	}
	return remote
}

func featureClustersSuffix() string {
	return fmt.Sprint(time.Now().UnixNano())
}

// featureClustersRegister registers cluster B under id and waits until it is
// healthy. The registration is removed after the test's later cleanups.
func featureClustersRegister(t *testing.T, admin *APIClient, id string) {
	t.Helper()
	featureClustersPostCluster(t, admin, id, string(podReachableKubeconfig(t, clusterBKindName())))
	featureClustersWaitPhase(t, admin, id, "Healthy")
}

func featureClustersPostCluster(t *testing.T, admin *APIClient, id, kubeconfig string) {
	t.Helper()
	resp, body, err := admin.Post("/clusters", map[string]string{"name": id, "displayName": id, "kubeconfig": kubeconfig})
	if err != nil {
		t.Fatalf("register cluster %s: %v", id, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register cluster %s: status=%d body=%s", id, resp.StatusCode, body)
	}
	t.Cleanup(func() {
		if r, _, _ := admin.Delete("/clusters/" + id); r != nil {
			_ = r.Body.Close()
		}
	})
}

type featureClustersView struct {
	Name          string `json:"name"`
	Phase         string `json:"phase"`
	ServerVersion string `json:"serverVersion"`
	LastCheckTime string `json:"lastCheckTime"`
}

func featureClustersFind(admin *APIClient, id string) (featureClustersView, string) {
	resp, body, err := admin.Get("/clusters")
	if err != nil {
		return featureClustersView{}, err.Error()
	}
	_ = resp.Body.Close()
	var list struct {
		Items []featureClustersView `json:"items"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &list) != nil {
		return featureClustersView{}, fmt.Sprintf("GET /clusters: status=%d body=%s", resp.StatusCode, body)
	}
	for _, item := range list.Items {
		if item.Name == id {
			return item, string(body)
		}
	}
	return featureClustersView{}, "not listed: " + string(body)
}

func featureClustersWaitPhase(t *testing.T, admin *APIClient, id, phase string) featureClustersView {
	t.Helper()
	var view featureClustersView
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		var detail string
		view, detail = featureClustersFind(admin, id)
		return view.Phase == phase, "waiting for phase " + phase + ": " + detail
	})
	return view
}

// featureClustersCreate creates a custom resource and removes it after the test.
func featureClustersCreate(t *testing.T, env *Env, gvr schema.GroupVersionResource, kind, name string,
	annotations map[string]any, spec map[string]any) *unstructured.Unstructured {
	t.Helper()
	meta := map[string]any{"name": name}
	if annotations != nil {
		meta["annotations"] = annotations
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": kind, "metadata": meta, "spec": spec,
	}}
	resources := env.Dyn.Resource(gvr).Namespace("")
	if kind != "GameTemplate" {
		obj.SetNamespace(featureClustersNS)
		resources = env.Dyn.Resource(gvr).Namespace(featureClustersNS)
	}
	created, err := resources.Create(t.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create %s %s: %v", kind, name, err)
	}
	cleanupCreatedCR(t.Context(), t, resources, name, created.GetUID())
	return created
}

// featureClustersServer creates a busybox template and a server of the same name.
func featureClustersServer(t *testing.T, env *Env, name string, extra map[string]any) *unstructured.Unstructured {
	t.Helper()
	tmpl := newBusyboxTemplate(name)
	spec, _ := tmpl.Object["spec"].(map[string]any)
	for k, v := range extra {
		spec[k] = v
	}
	featureClustersCreate(t, env, gameTemplateGVR, "GameTemplate", name, nil, spec)
	return featureClustersCreate(t, env, gameServerGVR, "GameServer", name, nil,
		map[string]any{"templateRef": map[string]any{"name": name}})
}

// featureClustersExpect sends one request and requires the status.
func featureClustersExpect(t *testing.T, c *APIClient, method, path string, body any, want int) []byte {
	t.Helper()
	return checkedWorkloadRequest(t, c, method, path, body, want)
}

func featureClustersContains(raw []byte, part string) bool {
	return strings.Contains(string(raw), part)
}
