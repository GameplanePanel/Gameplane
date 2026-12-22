//go:build e2e

package e2e

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// TestGameServer_ShutdownGraceLetsSaveFinishOnEviction evicts a running game
// the way a node drain does, with a "game" that needs 40 seconds to save after
// SIGTERM. That is longer than the Kubernetes default of 30 seconds, so the
// save only reaches the volume because the template asks for more time. The
// replacement pod then loads it.
func TestGameServer_ShutdownGraceLetsSaveFinishOnEviction(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	ns := "gameplane-games"
	suffix := strconv.FormatInt(time.Now().UnixNano()%1e10, 10)
	tmpl := "e2e-grace-tmpl-" + suffix
	gs := "e2e-grace-" + suffix
	pod := gs + "-0"

	// Startup copies the saved world to /tmp/loaded, so the replacement pod
	// shows what it read. The save is written only at the end of the 40 s.
	script := `cp /data/world /tmp/loaded 2>/dev/null || echo new > /tmp/loaded
trap 'sleep 40; echo saved > /data/world; sync; exit 0' TERM
touch /tmp/ready
while true; do sleep 1; done`
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameTemplate",
		"metadata":   map[string]any{"name": tmpl},
		"spec": map[string]any{
			"displayName":                   "E2E shutdown grace",
			"game":                          "busybox",
			"version":                       "1",
			"image":                         "busybox:1.36",
			"command":                       []any{"sh", "-c", script},
			"terminationGracePeriodSeconds": int64(120),
			"storage":                       map[string]any{"mountPath": "/data"},
			"probes": map[string]any{
				"readiness": map[string]any{
					"exec":          map[string]any{"command": []any{"test", "-f", "/tmp/ready"}},
					"periodSeconds": int64(2),
				},
			},
			"ports": []any{
				map[string]any{"name": "noop", "containerPort": int64(12345), "advertise": true, "protocol": "TCP"},
			},
		},
	}}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Create(ctx, obj, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create template %s: %v", tmpl, err)
	}
	t.Cleanup(func() {
		_ = envInstance.Dyn.Resource(gameTemplateGVR).Delete(context.Background(), tmpl, metav1.DeleteOptions{})
	})
	applyBusyboxGameServer(t, ns, gs, tmpl)

	loaded := func() string {
		t.Helper()
		out, err := envInstance.Kubectl(t.Context(), "exec", "-n", ns, "pod/"+pod, "-c", "game", "--", "cat", "/tmp/loaded")
		if err != nil {
			t.Fatalf("read loaded world: %v (%s)", err, out)
		}
		return strings.TrimSpace(out)
	}

	first := waitGameContainerReady(t, ns, pod, 4*time.Minute)
	if grace := first.Spec.TerminationGracePeriodSeconds; grace == nil || *grace != 120 {
		t.Fatalf("pod terminationGracePeriodSeconds = %v, want 120", grace)
	}
	if got := loaded(); got != "new" {
		t.Fatalf("first start loaded %q, want a new world", got)
	}

	if err := envInstance.K8s.CoreV1().Pods(ns).EvictV1(ctx, &policyv1.Eviction{
		ObjectMeta: metav1.ObjectMeta{Name: pod, Namespace: ns},
	}); err != nil {
		t.Fatalf("evict %s: %v", pod, err)
	}
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		p, err := envInstance.K8s.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{})
		if err != nil {
			return false, "get replacement pod: " + err.Error()
		}
		return p.UID != first.UID, "the evicted pod is still shutting down"
	})

	waitGameContainerReady(t, ns, pod, 4*time.Minute)
	if got := loaded(); got != "saved" {
		t.Fatalf("restart loaded %q, want the world saved during shutdown", got)
	}
}
