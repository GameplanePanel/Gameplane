package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// captureStatusResp is the canonical status.capture nested shape shared
// by the enable/disable responses (rest-api.md's "Enable Capture on
// GameServer" / "Disable Capture on GameServer" sections) — there is no
// flattened status.captureReady/status.captureMessage. ActiveCapture and
// LastCaptureTime marshal to a JSON null (not an omitted key) when unset,
// so they intentionally carry no `omitempty`.
type captureStatusResp struct {
	Ready           bool    `json:"ready"`
	ActiveCapture   *string `json:"activeCapture"`
	LastCaptureTime *string `json:"lastCaptureTime"`
	SidecarRestarts int32   `json:"sidecarRestarts"`
}

type captureToggleResp struct {
	Name   string `json:"name"`
	Status struct {
		Capture captureStatusResp `json:"capture"`
	} `json:"status"`
}

// captureEnable enables packet capture on a GameServer by patching
// spec.capture.enabled to true. The operator owns everything downstream
// of that field (rule 10 — the API is a UX layer): it is the one that
// injects the capture sidecar into the running pod via the
// pods/ephemeralcontainers subresource. This handler never touches a pod
// directly, and enabling an already-enabled server is a no-op success
// (the contract's precondition list carries no "already enabled" error).
// POST /servers/{name}:capture-enable
func (h *captureHandler) captureEnable(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodPost, ":capture-enable")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	auditPath := fmt.Sprintf("/servers/%s:capture-enable", name)

	// A cluster operator who has not turned the capture feature on
	// cluster-wide is a configuration state, not a server failure: 501,
	// mirroring clusterOps.enabled's identical shape
	// (cluster_actions.go's notEnabled).
	if !h.requireCaptureEnabled(w, req, ns, name, auditPath) {
		return
	}

	u, err := k.GetServer(req.Context(), ns, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "server_not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	if u.GetDeletionTimestamp() != nil {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "terminating", http.StatusConflict) {
			return
		}
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("server is terminating; cannot enable capture"))
		return
	}

	if _, allowed := captureWorkloadBackend(req.Context(), k, u); !allowed {
		h.captureBackendDenied(w, req, name)
		return
	}
	patched, ok := h.patchCaptureEnabled(w, req, k, u, true)
	if !ok {
		return
	}

	if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "", http.StatusOK) {
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(captureToggleResponse(name, patched))
}

// captureDisable disables packet capture on a GameServer: it patches
// spec.capture.enabled to false (blocking any new capture immediately)
// and stops every capture still Pending/Running for the server. It does
// NOT remove the already-injected ephemeral container — Kubernetes
// provides no API to delete an ephemeral container once injected (see
// rest-api.md's Disable response description, and this feature's
// central asymmetry). The container lingers, idle, in
// pod.status.ephemeralContainerStatuses until the pod is next recreated
// (next scheduling, rollout, or manual delete); the pre-provisioned
// capture emptyDir volume is never removed by disable either.
// POST /servers/{name}:capture-disable
func (h *captureHandler) captureDisable(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodPost, ":capture-disable")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	auditPath := fmt.Sprintf("/servers/%s:capture-disable", name)

	u, err := k.GetServer(req.Context(), ns, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "server_not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	if _, allowed := captureWorkloadBackend(req.Context(), k, u); !allowed {
		h.captureBackendDenied(w, req, name)
		return
	}
	if enabled, _, _ := unstructured.NestedBool(u.Object, "spec", "capture", "enabled"); !enabled {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "already_disabled", http.StatusConflict) {
			return
		}
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("capture is not enabled on this server"))
		return
	}

	// Request a stop of every capture still Pending/Running before
	// clearing the capability, reusing kube.StopNetworkCapture
	// (kube/capture.go). That only sets the stop-requested annotation; the
	// operator stops the sidecar and completes each capture (F-259).
	target := access.Target{Name: name, Namespace: ns, UID: string(u.GetUID())}
	duty, ok := rbac.CaptureFrom(req.Context())
	if !ok {
		h.captureBackendDenied(w, req, name)
		return
	}
	active, err := activeCapturesForDisable(req.Context(), k, target, duty, false)
	if err == nil {
		err = stopActiveCaptures(req.Context(), k, active)
	}
	if errors.Is(err, errScopeDenied) {
		h.captureBackendDenied(w, req, name)
		return
	}
	if err != nil {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "stop_failed", http.StatusInternalServerError) {
			return
		}
		httperr.Write(w, req, err)
		return
	}

	patched, ok := h.patchCaptureEnabled(w, req, k, u, false)
	if !ok {
		return
	}

	if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "", http.StatusOK) {
		return
	}

	resp := captureToggleResponse(name, patched)
	// Disabling clears the capability immediately even though the
	// already-injected ephemeral container physically lingers until the
	// pod is recreated (see this handler's doc comment) — force
	// ready/activeCapture here rather than trusting status.capture,
	// which the operator has not necessarily reconciled to reflect that
	// yet (US2 acceptance scenario 4, rest-api.md's amended Disable
	// response description).
	resp.Status.Capture.Ready = false
	resp.Status.Capture.ActiveCapture = nil

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// stopActiveCaptures requests an asynchronous stop for each verified UID.
func stopActiveCaptures(ctx context.Context, k *kube.Client, captures []kube.NetworkCapture) error {
	for _, c := range captures {
		if _, err := stopAuthorizedCapture(ctx, k, &c); err != nil {
			return fmt.Errorf("stop network capture %s: %w", c.Name, err)
		}
	}
	return nil
}

// captureToggleResponse builds the enable/disable response body straight
// off the patched GameServer's raw unstructured status.capture (rather
// than through kube.GameServer's projection, which only carries the
// activeCapture subset earlier capture handlers needed) since this
// response's canonical shape needs the full
// ready/activeCapture/lastCaptureTime/sidecarRestarts set.
func captureToggleResponse(name string, u *unstructured.Unstructured) captureToggleResp {
	resp := captureToggleResp{Name: name}
	ready, _, _ := unstructured.NestedBool(u.Object, "status", "capture", "ready")
	resp.Status.Capture.Ready = ready
	if v, found, _ := unstructured.NestedString(u.Object, "status", "capture", "activeCapture"); found && v != "" {
		resp.Status.Capture.ActiveCapture = &v
	}
	if v, found, _ := unstructured.NestedString(u.Object, "status", "capture", "lastCaptureTime"); found && v != "" {
		resp.Status.Capture.LastCaptureTime = &v
	}
	if v, found, _ := unstructured.NestedInt64(u.Object, "status", "capture", "sidecarRestarts"); found {
		// status.capture.sidecarRestarts is int32 on the GameServer CRD type
		// (operator-authored, not client input), but NestedInt64 always widens
		// JSON numbers to int64. Clamp defensively rather than narrowing
		// blindly: this is a response builder with no request/writer to
		// return a 400 through, so an out-of-range value (a future operator
		// bug, an apiserver quirk) saturates instead of silently wrapping
		// into a negative restart count.
		switch {
		case v > math.MaxInt32:
			resp.Status.Capture.SidecarRestarts = math.MaxInt32
		case v < 0:
			resp.Status.Capture.SidecarRestarts = 0
		default:
			resp.Status.Capture.SidecarRestarts = int32(v)
		}
	}
	return resp
}
