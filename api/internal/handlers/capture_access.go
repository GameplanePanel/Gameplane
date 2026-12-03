package handlers

import (
	"context"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func permittedCapture(ctx context.Context, nc *kube.NetworkCapture) bool {
	d, checked := rbac.CaptureFrom(ctx)
	if !checked {
		return true
	}
	b, ok := access.ServerFrom(ctx)
	if !ok || !slices.ContainsFunc(nc.OwnerReferences, func(r metav1.OwnerReference) bool {
		return string(r.UID) == b.Server.Target.UID && r.Kind == "GameServer" && r.Name == b.Server.Target.Name && r.APIVersion == "gameplane.local/v1alpha1"
	}) {
		return false
	}
	switch {
	case nc.Annotations[kube.NodeCaptureNamespaceAnnotation] != "" || slices.Contains(nc.Finalizers, "gameplane.local/node-capture-cleanup"):
		return d.Node
	case nc.Annotations["gameplane.local/capture-pod-uid"] != "":
		return d.Server
	}
	// Before the controller chooses a backend trust only the admission pin.
	// Historical captures with no verifiable backend require both duties.
	switch nc.Annotations[kube.CaptureBackendAnnotation] {
	case "node":
		return d.Node
	case "server":
		return d.Server
	default:
		return d.Node && d.Server
	}
}

func captureWorkloadBackend(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) (string, bool) {
	d, checked := rbac.CaptureFrom(ctx)
	if !checked {
		return "", true
	}
	b, ok := access.ServerFrom(ctx)
	if !ok || string(obj.GetUID()) != b.Server.Target.UID {
		return "", false
	}
	if d.Node && d.Server {
		return "", true
	}
	node, _, _ := unstructured.NestedBool(obj.Object, "spec", "capture", "nodeDiagnostic")
	if !node {
		pod, err := k.Typed.CoreV1().Pods(obj.GetNamespace()).Get(ctx, obj.GetName()+"-0", metav1.GetOptions{})
		if err != nil {
			return "", false
		}
		node = pod.Annotations["gameplane.local/workload-security"] == "restricted"
	}
	if node {
		return "node", d.Node
	}
	return "server", d.Server
}
