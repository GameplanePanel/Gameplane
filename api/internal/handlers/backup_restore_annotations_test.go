package handlers

import (
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func TestBackupRestoreCRUDPreservesControllerMetadata(t *testing.T) {
	for _, tc := range []struct{ resource, kind string }{{"backups", "Backup"}, {"restores", "Restore"}} {
		t.Run(tc.kind, func(t *testing.T) {
			saved := newBackupFixture("saved", "Succeeded", "restic-snapshot")
			saved.SetAnnotations(map[string]string{access.RecoveryServerUID: "u1"})
			k := fakeKubeClient(saved)
			router := recoveryTestRouter(t, k)
			const reserved = "backup.gameplane.local/fixture"
			const retained = "restore.gameplane.local/fixture"
			const editable = "example.net/note"
			metadata := map[string]any{"name": "sample", "annotations": map[string]any{reserved: "submitted", editable: "first"}}
			spec := map[string]any{"serverRef": map[string]any{"name": "alpha"}}
			if tc.resource == "backups" {
				spec["strategy"] = "volume-snapshot"
			} else {
				spec["backupRef"] = map[string]any{"name": saved.GetName()}
			}
			body := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": tc.kind, "metadata": metadata, "spec": spec}
			if rr := do(t, router, "POST", "/"+tc.resource, body); rr.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rr.Code, rr.Body)
			}
			objects := k.Dynamic.Resource(kube.GVRs[tc.resource]).Namespace("gameplane-games")
			live, err := objects.Get(t.Context(), "sample", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			annotations := live.GetAnnotations()
			if annotations[access.RecoveryServerUID] != "u1" || annotations[reserved] != "" || annotations[editable] != "" {
				t.Fatalf("created annotations = %v", annotations)
			}
			annotations[reserved], annotations[retained], annotations[editable] = "operator", "keep", "first"
			live.SetAnnotations(annotations)
			if _, err := objects.Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			metadata["uid"], metadata["resourceVersion"] = string(live.GetUID()), live.GetResourceVersion()
			metadata["annotations"] = map[string]any{reserved: "submitted", editable: "second"}
			// Backups and stored restore requests are immutable. Even a
			// metadata-only request with the current identity must be refused.
			if rr := do(t, router, "PUT", "/"+tc.resource+"/sample", body); rr.Code != http.StatusForbidden {
				t.Fatalf("updated immutable recovery metadata: %d %s", rr.Code, rr.Body)
			}
			live, err = objects.Get(t.Context(), "sample", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := live.GetAnnotations(); got[reserved] != "operator" || got[retained] != "keep" || got[editable] != "first" || got[access.RecoveryServerUID] != "u1" {
				t.Fatalf("updated annotations = %v", got)
			}
		})
	}
}

func TestRecoveryConfirmationRetainsControllerMetadata(t *testing.T) {
	staged := newUploadRestoreFixture("waiting", "AwaitingConfirmation", 3, false)
	staged.SetAnnotations(map[string]string{access.RecoveryServerUID: "u1", "restore.gameplane.local/fixture": "operator"})
	k := fakeKubeClient(staged)
	router := recoveryTestRouter(t, k)
	update := staged.DeepCopy()
	update.SetAnnotations(map[string]string{access.RecoveryServerUID: "other", "restore.gameplane.local/fixture": "forged"})
	update.Object["spec"].(map[string]any)["upload"].(map[string]any)["confirmed"] = true
	if rr := do(t, router, http.MethodPut, "/restores/waiting", update); rr.Code != http.StatusOK {
		t.Fatalf("confirmation: %d %s", rr.Code, rr.Body)
	}
	live, err := k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(staged.GetNamespace()).Get(t.Context(), staged.GetName(), metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := live.GetAnnotations(); got[access.RecoveryServerUID] != "u1" || got["restore.gameplane.local/fixture"] != "operator" {
		t.Fatalf("confirmation lost controller metadata: %v", got)
	}
}
