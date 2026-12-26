//go:build envtest

package controller

import (
	"context"
	"fmt"
	"testing"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// The template's shutdown time reaches a new pod, a server override saved while
// the game runs leaves the pod template alone, and the next start applies it.
func TestGameServer_ShutdownGraceAppliesAtNextStart(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconciler(t, ns))

	tmpl := buildGameTemplate(uniqueName("grace"))
	tmpl.Spec.TerminationGracePeriodSeconds = ptrTo(int64(90))
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)
	if err := k8sClient.Create(context.Background(), buildGameServer(ns, "smp", tmpl.Name)); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	graceIs := func(want int64, replicas int32) func() (bool, string) {
		return func() (bool, string) {
			ss, ok := secEnvGetStatefulSet(t, ns, "smp")
			if !ok || ss.Spec.Replicas == nil {
				return false, "statefulset not created"
			}
			grace := ss.Spec.Template.Spec.TerminationGracePeriodSeconds
			if grace == nil || *grace != want || *ss.Spec.Replicas != replicas {
				return false, fmt.Sprintf("grace = %v, replicas = %d; want %d and %d", grace, *ss.Spec.Replicas, want, replicas)
			}
			return true, ""
		}
	}
	eventually(t, graceIs(90, 1))

	secLifecycleUpdateServer(t, ns, "smp", func(gs *gameplanev1alpha1.GameServer) {
		gs.Spec.TerminationGracePeriodSeconds = ptrTo(int64(200))
	})
	consistently(t, defaultEventuallyInterval*5, graceIs(90, 1))

	secLifecycleUpdateServer(t, ns, "smp", func(gs *gameplanev1alpha1.GameServer) { gs.Spec.Suspend = true })
	eventually(t, graceIs(90, 0))
	secLifecycleUpdateServer(t, ns, "smp", func(gs *gameplanev1alpha1.GameServer) { gs.Spec.Suspend = false })
	eventually(t, graceIs(200, 1))
}
