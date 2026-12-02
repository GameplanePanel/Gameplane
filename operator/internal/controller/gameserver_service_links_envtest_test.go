//go:build envtest

package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/types"
)

// A Service named like the server makes Kubernetes inject <NAME>_PORT=tcp://…
// into the pod; a Minecraft server named "mc" then reads MC_PORT as its own
// setting and never starts. New game pods turn service links off.
func TestGameServer_NewWorkloadDisablesServiceLinks(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconciler(t, ns))

	tmpl := buildGameTemplate(uniqueName("minecraft"))
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)

	if err := k8sClient.Create(context.Background(), buildGameServer(ns, "mc", tmpl.Name)); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	eventually(t, func() (bool, string) {
		var ss appsv1.StatefulSet
		if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "mc"}, &ss); err != nil {
			return false, "statefulset: " + err.Error()
		}
		if links := ss.Spec.Template.Spec.EnableServiceLinks; links == nil || *links {
			return false, "service links are on for the game pod"
		}
		return true, ""
	})
}
