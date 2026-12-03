package handlers

import (
	"context"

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
	return ok && d.Allows(b.Server.Target, nc)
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
