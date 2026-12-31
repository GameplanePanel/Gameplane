//go:build e2e

package e2e

import (
	"context"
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

// featureServersNamespace creates a second game namespace with the same Pod
// Security labels as the default one.
func featureServersNamespace(t *testing.T) string {
	t.Helper()
	namespaces := envInstance.K8s.CoreV1().Namespaces()
	games, err := namespaces.Get(t.Context(), featureServersNS, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get games namespace: %v", err)
	}
	labels := map[string]string{}
	for key, value := range games.Labels {
		if strings.HasPrefix(key, "pod-security.kubernetes.io/") {
			labels[key] = value
		}
	}
	name := featureServersName("ns")
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels}}
	if _, err := namespaces.Create(t.Context(), ns, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Minute)
		defer cancel()
		if err := namespaces.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			t.Errorf("delete namespace %s: %v", name, err)
		}
	})
	return name
}

// Not parallel: it upgrades the release.
func TestFeatureServers_Namespaces(t *testing.T) {
	other := featureServersNamespace(t)
	featureHelm(t, "--set", "operator.gameNamespaces[0]="+other,
		"--set", "nativeRBAC.additionalAPIGameNamespaces[0]="+other)
	admin := featureAdmin(t)
	first, second := featureServersName("list-a"), featureServersName("list-b")
	featureServersTemplate(t, first, nil)
	featureServersServer(t, featureServersNS, first, first, nil)
	featureServersServer(t, other, second, first, nil)
	// The operator finalizes the second server before the release rolls back.
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 2*time.Minute)
		defer cancel()
		servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(other)
		if err := servers.Delete(ctx, second, metav1.DeleteOptions{}); err != nil {
			t.Logf("delete %s: %v", second, err)
		}
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			_, err := servers.Get(ctx, second, metav1.GetOptions{})
			return err != nil, "waiting for " + second + " to be deleted"
		})
	})

	t.Run("servers from several namespaces are listed", func(t *testing.T) {
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			status, body := featureServersDo(t, admin, http.MethodGet, "/fleet/servers", nil)
			if status != http.StatusOK {
				return false, fmt.Sprintf("fleet: %d %s", status, body)
			}
			var fleet struct {
				Items []struct {
					Target struct{ Namespace, Name string } `json:"target"`
				} `json:"items"`
			}
			featureServersDecode(t, body, &fleet)
			found := map[string]string{}
			for _, item := range fleet.Items {
				found[item.Target.Name] = item.Target.Namespace
			}
			return found[first] == featureServersNS && found[second] == other, fmt.Sprintf("fleet: %v", found)
		})
		var namespaces struct {
			Namespaces []string `json:"namespaces"`
		}
		featureServersGet(t, admin, "/namespaces", &namespaces)
		if !slices.Contains(namespaces.Namespaces, other) || !slices.Contains(namespaces.Namespaces, featureServersNS) {
			t.Errorf("namespaces = %v", namespaces.Namespaces)
		}
		var filtered unstructured.UnstructuredList
		featureServersGet(t, admin, "/servers?namespace="+other, &filtered)
		var names []string
		for _, item := range filtered.Items {
			names = append(names, item.GetNamespace()+"/"+item.GetName())
		}
		if !slices.Equal(names, []string{other + "/" + second}) {
			t.Errorf("list filtered to %s: %v", other, names)
		}
	})
}
