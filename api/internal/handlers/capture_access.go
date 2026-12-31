package handlers

import (
	"context"
	"net/http"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// captureCluster checks the exact admission before any workload or gateway
// lookup. The file route revalidates after resolving the current capture phase
// so pending and expired captures retain their normal response codes.
func (h *captureHandler) captureCluster(w http.ResponseWriter, req *http.Request, method, suffix string) (*kube.Client, bool) {
	name := chi.URLParam(req, "name")
	if req.Method != method || req.URL.Path != "/servers/"+name+suffix || !rbac.CaptureAdmitted(req) {
		h.captureBackendDenied(w, req, name)
		return nil, false
	}
	k, ok := resolveAccessCluster(w, req, h.reg)
	if !ok {
		return nil, false
	}
	ns, ok := resolveNS(w, req)
	if !ok {
		return nil, false
	}
	b, ok := boundWorkload(req, h.reg, k, ns, name)
	if !ok || b.Revalidate == nil || b.Server.Object.GetDeletionTimestamp() != nil {
		h.captureBackendDenied(w, req, name)
		return nil, false
	}
	// POST can probe the capture backend before fetching the server. Reads
	// and deletes first reject a replaced server and then recheck authority
	// before disclosing metadata, probing a worker, or deleting a record.
	if req.Method == http.MethodPost && !h.requireCurrentCapture(w, req, k, name) {
		return nil, false
	}
	return k, true
}

// Refresh both the bound server decision and the credential that supplied its
// fleet permissions. A capture-only reader need not have general server.view.
func currentServerActor(ctx context.Context, k *kube.Client) (*auth.User, bool) {
	if !ws.StreamAuthorized(ctx) {
		return nil, false
	}
	b, bound := access.ServerFrom(ctx)
	rt := access.RuntimeFrom(ctx)
	if !bound || !accessRuntimeReady(rt) {
		return nil, false
	}
	t := b.Server.Target
	live, err := currentWorkloadRead(ctx, rt, k, t.Cluster, t.Namespace, workloadReadCheck{
		verify: func(id scope.WorkloadIdentity, _ db.Reader) error {
			if id.RegistrationUID != t.RegistrationUID || id.NamespaceUID != t.NamespaceUID {
				return errScopeChanged
			}
			return nil
		},
	})
	return live, err == nil && live != nil && ctx.Err() == nil
}

// Capture rows project several controls and conditionally expose filters.
// Refuse a stale projection on loss of any of the original capture duties.
func captureAuthorityCurrent(ctx context.Context, k *kube.Client) bool {
	live, ok := currentServerActor(ctx, k)
	if !ok {
		return false
	}
	b, bound := access.ServerFrom(ctx)
	if !bound {
		return false
	}
	requested, checked := rbac.CaptureFrom(ctx)
	if !checked {
		return false
	}
	u, t := auth.UserFromContext(ctx), b.Server.Target
	if _, token := auth.MCPTokenFromContext(ctx); token {
		// The MCP allowlist admits only the metadata collection. Its rows
		// carry no management controls or raw filters, even for admins.
		return requested == rbac.CaptureOperation(u, t.Cluster, t.Namespace, "read") &&
			requested == rbac.CaptureOperation(live, t.Cluster, t.Namespace, "read")
	}
	for _, op := range []string{"read", "enable", "disable", "start", "stop", "download", "delete"} {
		before := rbac.CaptureOperation(u, t.Cluster, t.Namespace, op)
		after := rbac.CaptureOperation(live, t.Cluster, t.Namespace, op)
		if before.Server && !after.Server || before.Node && !after.Node {
			return false
		}
	}
	for _, ns := range []string{t.Namespace, "*"} {
		if u.Can("captures:manage", true, t.Cluster, ns) && !live.Can("captures:manage", true, t.Cluster, ns) {
			return false
		}
	}
	return !u.Can("*", true, t.Cluster, "*") || live.Can("*", true, t.Cluster, "*")
}

func (h *captureHandler) requireCurrentCapture(w http.ResponseWriter, req *http.Request, k *kube.Client, target string) bool {
	if !captureAuthorityCurrent(req.Context(), k) {
		h.captureBackendDenied(w, req, target)
		return false
	}
	return true
}

func stopAuthorizedCapture(ctx context.Context, k *kube.Client, nc *kube.NetworkCapture) (*kube.NetworkCapture, error) {
	return k.StopReviewedCapture(ctx, nc, func() error {
		if !captureAuthorityCurrent(ctx, k) {
			return errScopeDenied
		}
		return nil
	})
}

func selectedCaptureID(req *http.Request) string {
	ids := req.URL.Query()["id"]
	if len(ids) != 1 {
		return ""
	}
	return ids[0]
}

func captureServer(ctx context.Context, k *kube.Client, ns, name string) (*kube.GameServer, error) {
	gs, err := k.GetGameServer(ctx, ns, name)
	if err != nil {
		return nil, err
	}
	if b, ok := access.ServerFrom(ctx); !ok || gs == nil || gs.DeletionTimestamp != nil || b.Server.Target.UID == "" ||
		gs.Namespace != b.Server.Target.Namespace || gs.Name != b.Server.Target.Name || string(gs.UID) != b.Server.Target.UID {
		return nil, apierrors.NewNotFound(kube.GVRs["servers"].GroupResource(), name)
	}
	return gs, nil
}

func (h *captureHandler) captureBackendDenied(w http.ResponseWriter, req *http.Request, target string) {
	if h.auditWriteOrFail(w, req, req.Method, req.URL.Path, target, "capture_backend_forbidden", http.StatusForbidden) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}
}

func permittedCapture(ctx context.Context, nc *kube.NetworkCapture) bool {
	d, checked := rbac.CaptureFrom(ctx)
	b, ok := access.ServerFrom(ctx)
	return checked && ok && nc != nil && nc.UID != "" && d.Allows(b.Server.Target, nc)
}

// activeCapturesForDisable preflights every child before any stop request.
// Revoking the host exception affects only workers owned by this server UID.
func activeCapturesForDisable(ctx context.Context, k *kube.Client, target access.Target, duty rbac.CaptureDuty, nodeOnly bool) ([]kube.NetworkCapture, error) {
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
		if !anyBackend.Allows(target, &c) {
			continue
		}
		if c.UID == "" || !duty.Allows(target, &c) {
			return nil, errScopeDenied
		}
		active = append(active, c)
	}
	return active, nil
}

func captureWorkloadBackend(ctx context.Context, k *kube.Client, obj *unstructured.Unstructured) (string, bool) {
	d, checked := rbac.CaptureFrom(ctx)
	b, ok := access.ServerFrom(ctx)
	if !checked || !ok || obj == nil || b.Server.Object == nil || obj.GetDeletionTimestamp() != nil ||
		obj.GetNamespace() != b.Server.Target.Namespace || obj.GetName() != b.Server.Target.Name ||
		obj.GetUID() == "" || string(obj.GetUID()) != b.Server.Target.UID ||
		!sameCaptureInputs(b.Server.Object, obj) {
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
		if k == nil || k.Typed == nil {
			return ""
		}
		pod, err := k.ServerPod(ctx, obj.GetNamespace(), obj.GetName(), obj.GetUID())
		if err != nil {
			return ""
		}
		// Any profile of the operator's restricted mode ("restricted" or
		// "image-default") forbids the in-pod recorder.
		node = pod.Annotations["gameplane.local/workload-security"] != ""
	}
	if node {
		return "node"
	}
	return "server"
}

type captureControls struct {
	EditRetention bool  `json:"editRetention"`
	Read          bool  `json:"read"`
	Enabled       *bool `json:"enabled,omitempty"`
	Enable        bool  `json:"enable"`
	Disable       bool  `json:"disable"`
	Start         bool  `json:"start"`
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
	if _, mcp := auth.MCPTokenFromContext(ctx); mcp {
		return c
	}
	c.EditRetention = canSetCaptureRetention(ctx, k, u, b)
	c.Enable, c.Disable, c.Start = allows(duty("enable")), allows(duty("disable")), allows(duty("start"))
	if c.Disable && c.Enabled != nil && *c.Enabled {
		disable := duty("disable")
		if disable.Server != disable.Node {
			_, err := activeCapturesForDisable(ctx, k, t, disable, false)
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
	if _, mcp := auth.MCPTokenFromContext(ctx); mcp {
		return &captureItemControls{}
	}
	u, t := auth.UserFromContext(ctx), b.Server.Target
	allows := func(op string) bool { return rbac.CaptureOperation(u, t.Cluster, t.Namespace, op).Allows(t, nc) }
	return &captureItemControls{Stop: allows("stop"), Download: allows("download"), Delete: allows("delete")}
}

// A filter can contain player addresses. Keep the historical manager view;
// the granular metadata projection discloses only that a filter was set.
func captureFilterView(ctx context.Context, nc *kube.NetworkCapture) string {
	if nc == nil || filterString(nc.Spec.Filter) == "" {
		return ""
	}
	b, bound := access.ServerFrom(ctx)
	u := auth.UserFromContext(ctx)
	if _, token := auth.MCPTokenFromContext(ctx); token || !bound || u == nil || !permittedCapture(ctx, nc) {
		return configRedactedMarker
	}
	t := b.Server.Target
	full := rbac.CaptureDuty{Server: u.Can("captures:manage", true, t.Cluster, t.Namespace), Node: u.Can("captures:manage", true, t.Cluster, "")}
	if full.Allows(t, nc) {
		return filterString(nc.Spec.Filter)
	}
	return configRedactedMarker
}
