//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type clusterChoicesBody struct {
	Manager   string `json:"manager"`
	Available bool   `json:"available"`
	Items     []struct {
		Name string   `json:"name"`
		Hint string   `json:"hint"`
		Keys []string `json:"keys"`
	} `json:"items"`
}

func (c clusterChoicesBody) names() []string {
	names := make([]string, 0, len(c.Items))
	for _, item := range c.Items {
		names = append(names, item.Name)
	}
	return names
}

func readClusterChoices(t *testing.T, cli *APIClient, path string, want int) (clusterChoicesBody, string) {
	t.Helper()
	resp, body, err := cli.Get(path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("GET %s: got %d, want %d: %s", path, resp.StatusCode, want, body)
	}
	var out clusterChoicesBody
	if want == http.StatusOK {
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatalf("decode %s: %v: %s", path, err, body)
		}
	}
	return out, string(body)
}

// TestAPI_ClusterChoices reads every list a form offers, uses a listed pool
// and a listed Secret on a real server, and checks that a read-only user gets
// none of the names.
func TestAPI_ClusterChoices(t *testing.T) {
	t.Parallel()

	const ns, pool, value = "gameplane-games", "pool-us-east", "e2e-choice-hidden-value"
	ctx := t.Context()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	tmpl, gs := "e2e-choice-tmpl-"+suffix, "e2e-choice-"+suffix
	owned, foreign := "e2e-choice-own-"+suffix, "e2e-choice-other-"+suffix
	applyBusyboxTemplate(t, tmpl)

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)
	viewerName, viewerPhrase, _ := envInstance.CreateUser(t, admin, "viewer", "e2e-choice-viewer")
	viewer := envInstance.APIClient(t, viewerName, viewerPhrase)
	defer viewer.Close()

	pools, body := readClusterChoices(t, admin, "/address-pools?namespace="+ns, http.StatusOK)
	if pools.Manager != "metallb" || !pools.Available || !slices.Contains(pools.names(), pool) {
		t.Fatalf("address pools = %s, want %s from metallb", body, pool)
	}
	namespaces, body := readClusterChoices(t, admin, "/admin/config/general/namespaces", http.StatusOK)
	if !namespaces.Available || !slices.Contains(namespaces.names(), ns) || slices.Contains(namespaces.names(), "kube-system") {
		t.Fatalf("managed namespaces = %s", body)
	}

	server := func(env []any) map[string]any {
		in := securityServerBody(ns, gs, tmpl, nil)
		spec := in["spec"].(map[string]any)
		spec["networking"] = map[string]any{"expose": "LoadBalancer", "addressPool": pool}
		if env != nil {
			spec["env"] = env
		}
		return in
	}
	resp, raw, err := admin.Post("/servers?namespace="+ns, server(nil))
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server: got %d: %s", resp.StatusCode, raw)
	}
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	t.Cleanup(func() { _ = servers.Delete(context.WithoutCancel(ctx), gs, metav1.DeleteOptions{}) })
	envInstance.Eventually(t, 120*time.Second, func() (bool, string) {
		live, err := servers.Get(ctx, gs, metav1.GetOptions{})
		if err != nil {
			return false, "get server: " + err.Error()
		}
		cond := findCondition(live.Object, "AddressAssignment")
		return cond != nil && cond["reason"] == "Assigned", fmt.Sprintf("address assignment = %v", cond)
	})

	live, err := servers.Get(ctx, gs, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get server: %v", err)
	}
	secrets := envInstance.K8s.CoreV1().Secrets(ns)
	for name, owners := range map[string][]metav1.OwnerReference{
		owned:   {{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: gs, UID: live.GetUID()}},
		foreign: nil,
	} {
		sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, OwnerReferences: owners}, StringData: map[string]string{"token": value, "password": value}}
		if _, err := secrets.Create(ctx, sec, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create secret %s: %v", name, err)
		}
		t.Cleanup(func() { _ = secrets.Delete(context.WithoutCancel(ctx), name, metav1.DeleteOptions{}) })
	}
	path := "/servers/" + gs + "/secrets?namespace=" + ns
	listed, body := readClusterChoices(t, admin, path, http.StatusOK)
	at := slices.Index(listed.names(), owned)
	if at < 0 || slices.Contains(listed.names(), foreign) || strings.Contains(body, value) {
		t.Fatalf("server secrets = %s, want %s without %s or a value", body, owned, foreign)
	}
	if !slices.Equal(listed.Items[at].Keys, []string{"password", "token"}) {
		t.Fatalf("keys of %s = %v", owned, listed.Items[at].Keys)
	}

	// A listed Secret is never refused on save. The operator's status writes
	// can outdate one attempt, so read and save again on a conflict.
	env := []any{map[string]any{"name": "E2E_TOKEN", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": owned, "key": "token"}}}}
	envInstance.Eventually(t, 60*time.Second, func() (bool, string) {
		resp, raw, err := admin.Do(http.MethodPut, "/servers/"+gs+"?namespace="+ns, server(env))
		if err != nil {
			return false, "save server: " + err.Error()
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusConflict {
			t.Fatalf("save server with a listed Secret: got %d: %s", resp.StatusCode, raw)
		}
		return resp.StatusCode == http.StatusOK, "save conflicts"
	})
	live, err = servers.Get(ctx, gs, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get saved server: %v", err)
	}
	saved, _, _ := unstructured.NestedSlice(live.Object, "spec", "env")
	if len(saved) != 1 {
		t.Fatalf("saved environment = %v", saved)
	}

	pathPools := "/servers/" + gs + "/address-pools?namespace=" + ns
	readClusterChoices(t, admin, pathPools, http.StatusOK)
	for _, refused := range []string{"/address-pools?namespace=" + ns, pathPools, path, "/admin/config/general/namespaces"} {
		if _, body := readClusterChoices(t, viewer, refused, http.StatusForbidden); strings.Contains(body, pool) || strings.Contains(body, owned) {
			t.Errorf("GET %s told a read-only user a name: %s", refused, body)
		}
	}
}
