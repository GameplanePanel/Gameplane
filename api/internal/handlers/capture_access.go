package handlers

import (
	"context"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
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

// activeCapturesForDisable preflights every child before any stop request.
// Revoking the host exception affects only workers owned by this server UID.
func activeCapturesForDisable(ctx context.Context, k *kube.Client, target access.Target, duty *rbac.CaptureDuty, nodeOnly bool) ([]kube.NetworkCapture, error) {
	captures, err := k.ListNetworkCaptures(ctx, target.Namespace, target.Name)
	if err != nil {
		return nil, err
	}
	active := captures[:0]
	anyBackend := rbac.CaptureDuty{Node: true, Server: true}
	nodeBackend := rbac.CaptureDuty{Node: true}
	for _, c := range captures {
		if c.Status.Phase != "" && c.Status.Phase != kube.CapturePhasePending && c.Status.Phase != kube.CapturePhaseRunning {
			continue
		}
		if nodeOnly && !nodeBackend.Allows(target, &c) {
			continue
		}
		if duty != nil {
			if !anyBackend.Allows(target, &c) {
				continue
			}
			if !duty.Allows(target, &c) {
				return nil, errScopeDenied
			}
		}
		active = append(active, c)
	}
	return active, nil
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
	mode := currentCaptureBackend(ctx, k, obj)
	return mode, mode == "node" && d.Node || mode == "server" && d.Server
}

func currentCaptureBackend(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) string {
	node, _, _ := unstructured.NestedBool(obj.Object, "spec", "capture", "nodeDiagnostic")
	if !node {
		pod, err := k.Typed.CoreV1().Pods(obj.GetNamespace()).Get(ctx, obj.GetName()+"-0", metav1.GetOptions{})
		if err != nil {
			return ""
		}
		node = pod.Annotations["gameplane.local/workload-security"] == "restricted"
	}
	if node {
		return "node"
	}
	return "server"
}

type captureControls struct {
	Read    bool  `json:"read"`
	Enabled *bool `json:"enabled,omitempty"`
	Enable  bool  `json:"enable"`
	Disable bool  `json:"disable"`
	Start   bool  `json:"start"`
}

func workloadCaptureControls(ctx context.Context, k *kube.Client, u *auth.User, b access.Binding) captureControls {
	t := b.Server.Target
	duty := func(op string) rbac.CaptureDuty { return rbac.CaptureOperation(u, t.Cluster, t.Namespace, op) }
	read := duty("read")
	c := captureControls{Read: (read.Node || read.Server) && b.Snapshot.CaptureView(b.Server.Gates(ctx))}
	if !c.Read {
		return c
	}
	var mode string
	resolved := false
	allows := func(d rbac.CaptureDuty) bool {
		if d.Node == d.Server {
			return d.Node
		}
		if !resolved {
			mode, resolved = currentCaptureBackend(ctx, k, b.Server.Object), true
		}
		return mode == "node" && d.Node || mode == "server" && d.Server
	}
	if allows(read) {
		enabled, _, _ := unstructured.NestedBool(b.Server.Object.Object, "spec", "capture", "enabled")
		c.Enabled = &enabled
	}
	c.Enable, c.Disable, c.Start = allows(duty("enable")), allows(duty("disable")), allows(duty("start"))
	if c.Disable && c.Enabled != nil && *c.Enabled {
		disable := duty("disable")
		if disable.Server != disable.Node {
			_, err := activeCapturesForDisable(ctx, k, t, &disable, false)
			c.Disable = err == nil
		}
	}
	return c
}

type captureItemControls struct {
	Stop     bool `json:"stop"`
	Download bool `json:"download"`
	Delete   bool `json:"delete"`
}

func captureRowControls(ctx context.Context, nc *kube.NetworkCapture) *captureItemControls {
	b, ok := access.ServerFrom(ctx)
	if !ok {
		return nil
	}
	u, t := auth.UserFromContext(ctx), b.Server.Target
	allows := func(op string) bool { return rbac.CaptureOperation(u, t.Cluster, t.Namespace, op).Allows(t, nc) }
	return &captureItemControls{Stop: allows("stop"), Download: allows("download"), Delete: allows("delete")}
}

// A filter can contain player addresses. Keep the historical manager view;
// the granular metadata projection discloses only that a filter was set.
func captureFilterView(ctx context.Context, nc *kube.NetworkCapture) string {
	value := filterString(nc.Spec.Filter)
	b, bound := access.ServerFrom(ctx)
	if !bound || value == "" {
		return value
	}
	u, t := auth.UserFromContext(ctx), b.Server.Target
	full := rbac.CaptureDuty{Server: u.Can("captures:manage", true, t.Cluster, t.Namespace), Node: u.Can("captures:manage", true, t.Cluster, "")}
	if full.Allows(t, nc) {
		return value
	}
	return configRedactedMarker
}
