//go:build envtest

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestDestinations_ClusterDispatch_Isolation proves that the Destinations
// handler correctly isolates objects per cluster: an unknown cluster returns
// 400, an empty cluster returns a valid 200 with an empty list, and the
// default local cluster returns 200.
func TestDestinations_ClusterDispatch_Isolation(t *testing.T) {
	remote := uniqueResourceName("paired")
	env := pairedDispatchEnv(t, remote)
	r := destinationRouterFor(t, &access.Runtime{Store: env.store, Registry: env.registry})
	name := uniqueResourceName("local-repo")
	created := do(t, r, http.MethodPost, "/backup-destinations", destinationCreate{Name: name, URL: "s3:archive", Password: "private"})
	if created.Code != http.StatusOK {
		t.Fatalf("create local destination: %d %s", created.Code, created.Body)
	}
	t.Cleanup(func() {
		_ = kubeC.Typed.CoreV1().Secrets(scope.DefaultNamespace).Delete(context.Background(), name, metav1.DeleteOptions{})
	})
	if resp := do(t, r, http.MethodGet, "/backup-destinations?cluster=ghost", nil); resp.Code != http.StatusBadRequest {
		t.Fatalf("unknown cluster: %d %s", resp.Code, resp.Body)
	}
	for _, suffix := range []string{"", "?cluster=local", "?cluster=" + remote} {
		resp := do(t, r, http.MethodGet, "/backup-destinations"+suffix, nil)
		var listed destinationListResp
		if err := json.Unmarshal(resp.Body.Bytes(), &listed); err != nil || resp.Code != http.StatusOK || listed.Items == nil {
			t.Fatalf("destinations %s: %d %s", suffix, resp.Code, resp.Body)
		}
		if suffix == "?cluster="+remote {
			if len(listed.Items) != 0 {
				t.Fatalf("paired cluster returned %v", listed.Items)
			}
			continue
		}
		found := false
		for _, item := range listed.Items {
			if item.Name == name && item.UID != "" {
				found = true
			}
		}
		if !found {
			t.Fatalf("local destination missing from %s", suffix)
		}
	}
}

// TestEvents_ClusterDispatch_UnknownClusterRejected proves that the Events
// handler (SSE stream) resolves the cluster BEFORE writing any response headers,
// so an unknown ?cluster= yields a clean 400 instead of a half-open stream.
func TestEvents_ClusterDispatch_UnknownClusterRejected(t *testing.T) {
	rt := &access.Runtime{Store: secAuditStore(t), Registry: clusterTestRegistry(kubeC)}
	admin := workloadTestActor(t, rt.Store, "event-admin", "admin")
	r := eventSessionRouter(t, rt, admin.ID)
	resp := do(t, r, http.MethodGet, "/events?cluster=ghost", nil)
	if resp.Code != http.StatusBadRequest || resp.Header().Get("Content-Type") == "text/event-stream" {
		t.Fatalf("unknown cluster opened a stream: %d %s", resp.Code, resp.Body)
	}
}
