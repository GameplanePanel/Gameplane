package rbac

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"k8s.io/apimachinery/pkg/types"
)

// CaptureDuty carries the backends allowed by the current operation and target.
type CaptureDuty struct {
	Server, Node bool
	// The handler performs a second read. Downloads cannot follow a
	// replacement between the initial permission check and that read.
	captureUID types.UID
	backend    string
	request    *captureRequest
}
type captureKey struct{}

type captureRequest struct {
	method, path, query string
	pin                 kube.WorkloadClientPin
}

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
		httperr.WriteCode(w, r, http.StatusInternalServerError, errors.New("audit write failed"))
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
	if rt := access.RuntimeFrom(req.Context()); rt != nil && rt.Registry != nil {
		d.request = &captureRequest{method: req.Method, path: req.URL.Path, query: req.URL.RawQuery, pin: rt.Registry.PinWorkloadClient(cl)}
	}
	if path == ":capture-node-enable" || path == ":capture-node-disable" {
		d.Server = false
	}
	return d, true
}

// CaptureAdmitted verifies that a downstream handler is serving precisely
// the operation and cluster client authorized before Chi routing.
func CaptureAdmitted(req *http.Request) bool {
	ctx := req.Context()
	rt := access.RuntimeFrom(ctx)
	b, bound := access.ServerFrom(ctx)
	d, ok := ctx.Value(captureKey{}).(CaptureDuty)
	r := d.request
	return bound && ok && (d.Server || d.Node) && r != nil && rt != nil && rt.Registry != nil &&
		r.method == req.Method && r.path == req.URL.Path && r.query == req.URL.RawQuery &&
		r.pin.Current(rt.Registry, b.Server.Target.Cluster)
}

// CaptureDownloadAdmitted restricts sidecar and gateway handoff to the exact
// capture and workload selected by the download dispatcher.
func CaptureDownloadAdmitted(req *http.Request, target gatewayprotocol.CaptureTarget) bool {
	if !CaptureAdmitted(req) {
		return false
	}
	b, _ := access.ServerFrom(req.Context())
	d, _ := CaptureFrom(req.Context())
	t := b.Server.Target
	ids := req.URL.Query()["id"]
	return req.Method == http.MethodGet && req.URL.Path == "/servers/"+t.Name+":capture-file" &&
		target.Cluster == t.Cluster && target.Namespace == t.Namespace && target.Name == t.Name && target.UID == t.UID &&
		len(ids) == 1 && ids[0] != "" && ids[0] == target.Capture && d.captureUID != "" && string(d.captureUID) == target.CaptureUID
}

// CaptureFrom returns the authorized capture backend set for a bound request.
func CaptureFrom(ctx context.Context) (CaptureDuty, bool) {
	d, ok := ctx.Value(captureKey{}).(CaptureDuty)
	d.request = nil
	return d, ok
}

// Allows checks the capture's persisted backend and its trusted server owner.
func (d CaptureDuty) Allows(t access.Target, nc *kube.NetworkCapture) bool {
	if !kube.CaptureOwnedBy(nc, t.Namespace, t.Name, types.UID(t.UID)) ||
		d.captureUID != "" && (d.captureUID != nc.UID || d.backend != kube.CaptureBackend(nc)) {
		return false
	}
	switch kube.CaptureBackend(nc) {
	case "node":
		return d.Node
	case "server":
		return d.Server
	default:
		return d.Node && d.Server
	}
}

func bindCaptureDownload(ctx context.Context, b access.Binding, rt *access.Runtime, k *kube.Client, d *CaptureDuty, ids []string) (access.Binding, bool) {
	t := b.Server.Target
	if !currentTransferClient(rt, t.Cluster, k) || len(ids) != 1 || ids[0] == "" || b.ReadCurrent == nil {
		return b, false
	}
	id := ids[0]
	nc, err := k.GetNetworkCapture(ctx, t.Namespace, id)
	if err != nil || !currentTransferClient(rt, t.Cluster, k) || nc == nil || nc.Name != id || nc.UID == "" || !d.Allows(t, nc) {
		return b, false
	}
	d.captureUID, d.backend = nc.UID, kube.CaptureBackend(nc)
	reload := b.ReadCurrent
	b.ReadCurrent = nil
	b.Revalidate = func(check context.Context, person int64) bool {
		if person != b.Snapshot.UserID || !currentTransferClient(rt, t.Cluster, k) {
			return false
		}
		current, valid := reload(check)
		if !valid {
			return false
		}
		// Only the actual backend and its prerequisite views are needed.
		// A namespace grant cannot keep a cluster-wide node capture open.
		has := func(key, ns string) bool {
			return current.Snapshot.HasFleetAt(key, ns != "" && WorkloadPermissionAllowed(key, true))
		}
		allowed := CaptureDuty{
			Server: (infrastructureDuty{"captures:server:download", "captures:manage"}).grantedBy(t.Namespace, has),
			Node:   (infrastructureDuty{"captures:node:download", "captures:manage"}).grantedBy(t.Namespace, has),
		}
		live, err := k.GetNetworkCapture(check, t.Namespace, id)
		return err == nil && currentTransferClient(rt, t.Cluster, k) && live != nil && live.Name == id &&
			live.Status.Phase == kube.CapturePhaseCompleted && d.Allows(t, live) && allowed.Allows(t, live)
	}
	return b, true
}
