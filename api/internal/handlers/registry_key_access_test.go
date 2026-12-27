package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

func TestRegistryCredentialHasOnePurpose(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*corev1.Secret)
	}{
		{"namespace", func(s *corev1.Secret) { s.Namespace = "other" }},
		{"name", func(s *corev1.Secret) { s.Name = "other" }},
		{"uid", func(s *corev1.Secret) { s.UID = "" }},
		{"revision", func(s *corev1.Secret) { s.ResourceVersion = "" }},
		{"deleting", func(s *corev1.Secret) { now := metav1.Now(); s.DeletionTimestamp = &now }},
		{"controller", func(s *corev1.Secret) { s.OwnerReferences = []metav1.OwnerReference{{UID: "another"}} }},
		{"rcon", func(s *corev1.Secret) { s.Annotations["gameplane.local/rcon-server-a"] = "auth" }},
		{"sink", func(s *corev1.Secret) { s.Labels["gameplane.local/notification-sink"] = "true" }},
		{"dns", func(s *corev1.Secret) { s.Labels["gameplane.io/dns-credentials"] = "" }},
		{"type", func(s *corev1.Secret) { s.Type = corev1.SecretTypeBasicAuth }},
		{"host key", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := managedKeySecret()
			s.Labels[ManagedByLabel] = managedByValue
			s.Annotations = map[string]string{curseforgeShareAnnotation: "true"}
			r, k := shareRouter(t, s)
			MountRegistrySecrets(r, k, s.Namespace)
			client := k.Typed.(*kubefake.Clientset)
			bad := s.DeepCopy()
			if tc.change == nil {
				t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", bad.Name)
			} else {
				tc.change(bad)
			}
			client.PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
				return true, bad.DeepCopy(), nil
			})
			if data, err := registry.NewK8sSecretReader(k, s.Namespace)(t.Context(), s.Name); err == nil || len(data) != 0 {
				t.Fatal("provider read a conflicting credential")
			}
			const path = "/admin/registries/curseforge"
			var view shareView
			rr := do(t, r, http.MethodGet, path+"/share", nil)
			if rr.Code != http.StatusOK || json.Unmarshal(rr.Body.Bytes(), &view) != nil || view.Share || view.ManagedKey {
				t.Fatalf("unexpected sharing state: %d %s", rr.Code, rr.Body)
			}
			for _, share := range []bool{true, false} {
				if rr := do(t, r, http.MethodPut, path+"/share", map[string]bool{"share": share}); rr.Code != http.StatusConflict {
					t.Fatalf("set share %v: %d", share, rr.Code)
				}
			}
			if rr := putRegistrySecret(t, r, "curseforge", map[string]string{"apiKey": "unrelated"}); rr.Code != http.StatusConflict {
				t.Fatalf("rotate: %d", rr.Code)
			}
			if rr := do(t, r, http.MethodDelete, path+"/secret", nil); rr.Code != http.StatusConflict && rr.Code != http.StatusNotFound {
				t.Fatalf("remove: %d", rr.Code)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "update" || action.GetVerb() == "delete" || action.GetVerb() == "patch" {
					t.Fatalf("attempted %s of conflicting credential", action.GetVerb())
				}
			}
		})
	}
}

func TestRegistryReaderOnlyReturnsProviderKey(t *testing.T) {
	s := managedKeySecret()
	s.Data["unrelated"] = []byte("unrelated")
	_, k := shareRouter(t, s)
	key, err := registry.NewK8sSecretReader(k, s.Namespace)(t.Context(), s.Name)
	if err != nil || len(key) != 1 || string(key["apiKey"]) != "k" {
		t.Fatalf("provider key projection failed: %v", err)
	}
}
