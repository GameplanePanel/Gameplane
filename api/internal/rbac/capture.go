package rbac

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// CaptureDuty carries the backends allowed by the current operation and target.
type CaptureDuty struct{ Server, Node bool }
type captureKey struct{}

// CaptureOperation resolves backend-specific authority including its metadata view.
func CaptureOperation(u *auth.User, cluster, namespace, op string) CaptureDuty {
	return CaptureDuty{
		Server: InfrastructureAllowed(u, cluster, namespace, "captures:server:"+op, "captures:manage"),
		Node:   InfrastructureAllowed(u, cluster, namespace, "captures:node:"+op, "captures:manage"),
	}
}

func recordCaptureDenial(w http.ResponseWriter, r *http.Request, auditor *audit.Auditor, name, reason string, status int) bool {
	target := name
	if id := r.URL.Query().Get("id"); id != "" {
		target += ":" + id
	}
	if auditor == nil || auditor.WriteSync(r.Context(), r.Method, r.URL.Path, target, reason, status) != nil {
		http.Error(w, "audit write failed", http.StatusInternalServerError)
		return false
	}
	audit.MarkRecorded(r.Context())
	return true
}

func captureDuty(req *http.Request, u *auth.User, name, cl, ns string) (CaptureDuty, bool) {
	path := strings.TrimPrefix(req.URL.Path, "/servers/"+name)
	var op string
	switch req.Method + " " + path {
	case "GET :capture", "GET :captures":
		op = "read"
	case "GET :capture-file":
		op = "download"
	case "POST :capture-enable", "POST :capture-node-enable":
		op = "enable"
	case "POST :capture-disable", "POST :capture-node-disable":
		op = "disable"
	case "POST :capture-start":
		op = "start"
	case "POST :capture-stop":
		op = "stop"
	case "DELETE :capture":
		op = "delete"
	default:
		return CaptureDuty{}, false
	}
	d := CaptureOperation(u, cl, ns, op)
	if path == ":capture-node-enable" || path == ":capture-node-disable" {
		d.Server = false
	}
	return d, true
}

// CaptureFrom returns the authorized capture backend set for a bound request.
func CaptureFrom(ctx context.Context) (CaptureDuty, bool) {
	d, ok := ctx.Value(captureKey{}).(CaptureDuty)
	return d, ok
}

// Allows checks the capture's persisted backend and its trusted server owner.
func (d CaptureDuty) Allows(t access.Target, nc *kube.NetworkCapture) bool {
	if nc == nil || nc.DeletionTimestamp != nil || t.UID == "" || nc.Spec.ServerRef.Name != t.Name || nc.Namespace != t.Namespace ||
		!slices.ContainsFunc(nc.OwnerReferences, func(r metav1.OwnerReference) bool {
			return string(r.UID) == t.UID && r.Kind == "GameServer" && r.Name == t.Name && r.APIVersion == "gameplane.local/v1alpha1"
		}) {
		return false
	}
	switch {
	case nc.Annotations[kube.NodeCaptureNamespaceAnnotation] != "" || slices.Contains(nc.Finalizers, "gameplane.local/node-capture-cleanup"):
		return d.Node
	case nc.Annotations["gameplane.local/capture-pod-uid"] != "":
		return d.Server
	}
	switch nc.Annotations[kube.CaptureBackendAnnotation] {
	case "node":
		return d.Node
	case "server":
		return d.Server
	default:
		return d.Node && d.Server
	}
}

func bindCaptureDownload(ctx context.Context, b access.Binding, rt *access.Runtime, d CaptureDuty, id string) (access.Binding, bool) {
	t := b.Server.Target
	k, ok := rt.Registry.Get(t.Cluster)
	if !ok || id == "" {
		return b, false
	}
	nc, err := k.GetNetworkCapture(ctx, t.Namespace, id)
	if err != nil || !d.Allows(t, nc) || nc.UID == "" {
		return b, false
	}
	revalidate := b.Revalidate
	b.Revalidate = func(check context.Context, person int64) bool {
		if !revalidate(check, person) {
			return false
		}
		k, ok := rt.Registry.Get(t.Cluster)
		if !ok {
			return false
		}
		live, err := k.GetNetworkCapture(check, t.Namespace, id)
		return err == nil && live.UID == nc.UID && live.Status.Phase == kube.CapturePhaseCompleted && d.Allows(t, live)
	}
	return b, true
}
