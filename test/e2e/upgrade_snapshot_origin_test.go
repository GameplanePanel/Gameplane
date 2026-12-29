//go:build e2e

package e2e

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// verifySnapshotOrigins checks that the upgraded operator recorded an origin
// on the server's effective template snapshot. An older release saved none,
// and without it the panel offers no quick action or metric for the server.
func verifySnapshotOrigins(t *testing.T, ns, gs, tmpl string) {
	t.Helper()
	ctx := t.Context()
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		server, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(ctx, gs, metav1.GetOptions{})
		if err != nil {
			return false, "get GameServer: " + err.Error()
		}
		revision := server.GetAnnotations()["gameplane.local/effective-template-revision"]
		if len(revision) != 64 {
			return false, "waiting for the effective template revision"
		}
		template, err := envInstance.Dyn.Resource(gameTemplateGVR).Get(ctx, tmpl, metav1.GetOptions{})
		if err != nil {
			return false, "get GameTemplate: " + err.Error()
		}
		snapshots, err := envInstance.K8s.CoreV1().ConfigMaps(ns).List(ctx, metav1.ListOptions{
			LabelSelector: "gameplane.local/template-snapshot=" + string(server.GetUID())})
		if err != nil {
			return false, "list template snapshots: " + err.Error()
		}
		for _, cm := range snapshots.Items {
			if len(cm.Name) > 32 && cm.Name[len(cm.Name)-32:] == revision[:32] {
				return cm.Data["access-template-uid"] == string(template.GetUID()), "effective template snapshot has no origin"
			}
		}
		return false, "effective template snapshot not found"
	})
}
