//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/utils/ptr"
)

// TestAPI_StorageClassChoice places a new server on a storage other than the
// default, the way the dashboard does: read the list, create with a name from
// it, then check where the data is. One admin login.
func TestAPI_StorageClassChoice(t *testing.T) {
	t.Parallel()

	const ns, chosen, installDefault = "gameplane-games", "standard", "gameplane-e2e-install-default"
	suffix := strconv.FormatInt(time.Now().UnixNano()%1e10, 10)
	tmpl, gs := "e2e-storage-tmpl-"+suffix, "e2e-storage-"+suffix

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.cleanupAPIClient(t, adminUsername, adminPassword)

	resp, body, err := admin.Get("/storage-classes?namespace=" + ns)
	if err != nil {
		t.Fatalf("GET /storage-classes: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /storage-classes status=%d body=%s", resp.StatusCode, body)
	}
	var list struct {
		Available     bool   `json:"available"`
		DefaultName   string `json:"defaultName"`
		DefaultSource string `json:"defaultSource"`
		Items         []struct {
			Name string `json:"name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("decode /storage-classes: %v: %s", err, body)
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}
	if !list.Available || !slices.Contains(names, chosen) || !slices.Contains(names, installDefault) {
		t.Fatalf("classes = %s, want %q and %q", body, chosen, installDefault)
	}
	if list.DefaultName != installDefault || list.DefaultSource != "install" {
		t.Fatalf("default = %q from %q, want %q from install", list.DefaultName, list.DefaultSource, installDefault)
	}

	applyBusyboxTemplate(t, tmpl)
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).
			Delete(context.Background(), gs, metav1.DeleteOptions{})
	})
	resp, body, err = admin.Post("/servers", map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": gs, "namespace": ns},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": tmpl},
			"storage":     map[string]any{"size": "1Gi", "storageClassName": chosen},
		},
	})
	if err != nil {
		t.Fatalf("create server: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("create server status=%d body=%s", resp.StatusCode, body)
	}

	envInstance.Eventually(t, 90*time.Second, func() (bool, string) {
		live, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), gs, metav1.GetOptions{})
		if err != nil {
			return false, "get server: " + err.Error()
		}
		got, _, err := unstructured.NestedString(live.Object, "status", "storageClassName")
		return err == nil && got == chosen, "status.storageClassName = " + got
	})
	pvc, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(ns).Get(t.Context(), gs+"-data", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get data volume: %v", err)
	}
	if got := ptr.Deref(pvc.Spec.StorageClassName, ""); got != chosen {
		t.Fatalf("data volume class = %q, want %q", got, chosen)
	}
	waitPVCBound(t, ns, gs+"-data", 90*time.Second)
}
