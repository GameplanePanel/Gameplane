package handlers

import (
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

func TestBackupRestoreCRUDPreservesControllerMetadata(t *testing.T) {
	for _, tc := range []struct{ resource, kind string }{{"backups", "Backup"}, {"restores", "Restore"}} {
		t.Run(tc.kind, func(t *testing.T) {
			k := fakeKubeClient()
			router := mountResourcesRouter(k)
			const reserved = "backup.gameplane.local/fixture"
			const retained = "restore.gameplane.local/fixture"
			const editable = "example.net/note"
			metadata := map[string]any{"name": "sample", "annotations": map[string]any{reserved: "submitted", editable: "first"}}
			body := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": tc.kind, "metadata": metadata}
			if rr := do(t, router, "POST", "/"+tc.resource, body); rr.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rr.Code, rr.Body)
			}
			objects := k.Dynamic.Resource(kube.GVRs[tc.resource]).Namespace("gameplane-games")
			live, err := objects.Get(t.Context(), "sample", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := live.GetAnnotations(); len(got) != 1 || got[editable] != "first" {
				t.Fatalf("created annotations = %v", got)
			}
			live.SetAnnotations(map[string]string{reserved: "operator", retained: "keep", editable: "first"})
			if _, err := objects.Update(t.Context(), live, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			metadata["annotations"] = map[string]any{reserved: "submitted", editable: "second"}
			if rr := do(t, router, "PUT", "/"+tc.resource+"/sample", body); rr.Code != http.StatusOK {
				t.Fatalf("update: %d %s", rr.Code, rr.Body)
			}
			live, err = objects.Get(t.Context(), "sample", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got := live.GetAnnotations(); got[reserved] != "operator" || got[retained] != "keep" || got[editable] != "second" {
				t.Fatalf("updated annotations = %v", got)
			}
		})
	}
}
