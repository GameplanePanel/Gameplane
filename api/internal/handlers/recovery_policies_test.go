package handlers

import (
	"encoding/json"
	"net/http"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestRecoveryPoliciesRoundTripThroughGenericAPI(t *testing.T) {
	for _, resource := range []struct{ path, kind string }{{"backups", "Backup"}, {"schedules", "BackupSchedule"}} {
		t.Run(resource.path, func(t *testing.T) {
			k := fakeKubeClient()
			router := recoveryTestRouter(t, k)
			repository := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "repo", Namespace: scope.DefaultNamespace,
				UID: "repository-uid", Labels: map[string]string{destinationLabel: "true"}}}
			if _, err := k.Typed.CoreV1().Secrets(scope.DefaultNamespace).Create(t.Context(), repository, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			prepareRepository(t, k, repository.Name)
			spec := map[string]any{"serverRef": map[string]any{"name": "alpha"},
				"repoRef":  map[string]any{"name": repository.Name, "key": "repo"},
				"strategy": "restic-snapshot", "powerPolicy": "stop-copy-restart", "volumePolicy": "all-data"}
			if resource.path == "schedules" {
				spec["schedule"] = "* * * * *"
			}
			body := map[string]any{"apiVersion": "gameplane.local/v1alpha1", "kind": resource.kind,
				"metadata": map[string]any{"name": "recovery"}, "spec": spec}
			rr := do(t, router, http.MethodPost, "/"+resource.path+"/", body)
			if rr.Code != http.StatusCreated {
				t.Fatalf("create: %d %s", rr.Code, rr.Body)
			}
			rr = do(t, router, http.MethodGet, "/"+resource.path+"/recovery", nil)
			if rr.Code != http.StatusOK {
				t.Fatalf("read: %d %s", rr.Code, rr.Body)
			}
			var got struct {
				Spec struct {
					PowerPolicy, VolumePolicy string
					RepoRef                   any
				}
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.Spec.RepoRef != nil || got.Spec.PowerPolicy != "stop-copy-restart" || got.Spec.VolumePolicy != "all-data" {
				t.Fatalf("policies lost: %+v", got.Spec)
			}
		})
	}
}
