package controller

import (
	"context"
	"testing"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

// A pack server that hangs without crashing never becomes ready, and the
// StatefulSet then never replaces its pod. While a modpack change is Applying
// the old pod is evicted even though it has not failed (spec 035 walk,
// 2026-11-29: Remove stayed Applying on a server that did not start).
func TestRecoverUnreadyPodDuringModpackChange(t *testing.T) {
	running := corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}
	for _, tc := range []struct {
		name  string
		phase gp.ModpackPhase
		ready bool
		evict bool
	}{
		{"applying, pod not ready", gp.ModpackPhaseApplying, false, true},
		{"applying, pod ready", gp.ModpackPhaseApplying, true, false},
		{"applied, pod not ready", gp.ModpackPhaseApplied, false, false},
		{"backing up, pod not ready", gp.ModpackPhaseBackingUp, false, false},
		{"no modpack status, pod not ready", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gs, ss, pod := failedPodFixture()
			pod.Status.ContainerStatuses[0].State = running
			if tc.ready {
				pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			}
			if tc.phase != "" {
				gs.Status.Modpack = &gp.GameServerModpackStatus{Phase: tc.phase}
			}
			evictions := 0
			c := fake.NewClientBuilder().WithScheme(wipeScheme(t)).WithObjects(gs, ss, pod).WithInterceptorFuncs(interceptor.Funcs{
				SubResourceCreate: func(_ context.Context, _ client.Client, sub string, obj client.Object, _ client.Object, _ ...client.SubResourceCreateOption) error {
					if sub != "eviction" || obj.GetUID() != pod.UID {
						t.Fatalf("unexpected %s on %s", sub, obj.GetName())
					}
					evictions++
					return apierrors.NewTooManyRequests("disruption budget", 1)
				},
			}).Build()
			r := &GameServerReconciler{Client: c}
			retry, err := r.recoverObsoleteFailedPod(context.Background(), gs)
			if err != nil || (retry > 0) != tc.evict || (evictions == 1) != tc.evict {
				t.Fatalf("retry %v, evictions %d, error %v", retry, evictions, err)
			}
		})
	}
}
