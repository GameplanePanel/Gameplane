package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Until the operator first writes status, a packet capture
// may already be starting. Keep the dashboard's actions consistent with
// the stop, delete and concurrent-start checks.
func captureWirePhase(phase kube.CapturePhase) string {
	if phase == "" {
		return string(kube.CapturePhasePending)
	}
	return string(phase)
}

type captureListResp struct {
	Captures []captureItem `json:"captures"`
	Total    int           `json:"total"`
	Limit    int           `json:"limit"`
	Offset   int           `json:"offset"`
}

type captureItem struct {
	Controls       *captureItemControls `json:"controls,omitempty"`
	CaptureID      string               `json:"captureId"`
	UID            string               `json:"uid"`
	Phase          string               `json:"phase"`
	ServerName     string               `json:"serverName"`
	Filter         string               `json:"filter"`
	CreatedAt      string               `json:"createdAt"`
	StartedAt      string               `json:"startedAt"`
	CompletedAt    string               `json:"completedAt"`
	BytesWritten   int64                `json:"bytesWritten"`
	PacketsWritten int64                `json:"packetsWritten"`
	ExpiresAt      string               `json:"expiresAt,omitempty"`
}

// captureList lists captures for a server.
// GET /servers/{name}:captures
func (h *captureHandler) captureList(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodGet, ":captures")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	auditPath := fmt.Sprintf("/servers/%s:captures", name)

	if _, err := captureServer(req.Context(), k, ns, name); err != nil {
		if apierrors.IsNotFound(err) {
			if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, name, "server_not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, name, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	captures, err := k.ListNetworkCaptures(req.Context(), ns, name)
	if err != nil {
		if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, name, "list_failed", http.StatusInternalServerError) {
			return
		}
		httperr.Write(w, req, err)
		return
	}

	if isRemoteCluster(req) && !h.requireCurrentCapture(w, req, k, name) {
		return
	}
	view := h.captureRetentionView(req, ns, name)
	if !h.requireCurrentCapture(w, req, k, name) {
		return
	}

	// Audit the list before writing the response. research.md's Decision 4
	// (T010) rules list-auditing "RECOMMENDED" (audit-events.md §3.1 flags
	// it as a product decision outside that contract's scope, not a hard
	// FR-006 requirement) but implements it here per that recommendation.
	// shouldLog skips GET unconditionally, so this explicit call site is the
	// only way the row gets written at all — see auditWriteOrFail's doc
	// comment and the sibling GET routes in this file for the same pattern.
	if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, name, "", http.StatusOK) {
		return
	}

	if !h.requireCurrentCapture(w, req, k, name) {
		return
	}
	items := make([]captureItem, 0, len(captures))
	for _, c := range captures {
		if !permittedCapture(req.Context(), &c) || view.isExpired(c) {
			continue
		}
		items = append(items, captureItem{
			Controls:       captureRowControls(req.Context(), &c),
			CaptureID:      c.Name,
			UID:            string(c.UID),
			Phase:          captureWirePhase(c.Status.Phase),
			ServerName:     name,
			Filter:         captureFilterView(req.Context(), &c),
			CreatedAt:      formatTime(c.CreationTimestamp.Time),
			StartedAt:      formatOptionalTime(c.Status.StartTime),
			CompletedAt:    formatOptionalTime(c.Status.CompletionTime),
			BytesWritten:   quantityValue(c.Status.BytesWritten),
			PacketsWritten: c.Status.PacketsWritten,
			ExpiresAt:      view.expiresAt(c),
		})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(captureListResp{
		Captures: items,
		Total:    len(items),
		Limit:    100,
		Offset:   0,
	})
}

type captureGetResp struct {
	CaptureID          string `json:"captureId"`
	UID                string `json:"uid"`
	Phase              string `json:"phase"`
	ServerName         string `json:"serverName"`
	Filter             string `json:"filter"`
	MaxDurationSeconds int    `json:"maxDurationSeconds"`
	MaxSizeBytes       int64  `json:"maxSizeBytes"`
	CreatedAt          string `json:"createdAt"`
	StartedAt          string `json:"startedAt"`
	CompletedAt        string `json:"completedAt"`
	BytesWritten       int64  `json:"bytesWritten"`
	PacketsWritten     int64  `json:"packetsWritten"`
	ExpiresAt          string `json:"expiresAt,omitempty"`
}

// captureGet gets a single capture by ID.
//
// Deliberately NOT audited. research.md's Decision 4 (T010) rules get-status
// out of FR-006's mandatory set — unlike list and download, which are
// audited explicitly elsewhere in this file — and this handler was reviewed
// to confirm it does not call the generic middleware's write path either
// (shouldLog excludes GET, so nothing would fire even if it tried). Do not
// add an explicit audit write here without re-litigating that ruling first.
// GET /servers/{name}:capture?id={id}
func (h *captureHandler) captureGet(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodGet, ":capture")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	captureID := selectedCaptureID(req)

	if captureID == "" {
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("id is required"))
		return
	}

	if _, err := captureServer(req.Context(), k, ns, name); err != nil {
		if apierrors.IsNotFound(err) {
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		} else {
			httperr.Write(w, req, err)
		}
		return
	}

	nc, err := h.resolveCapture(req, k, ns, name, captureID)
	if err != nil {
		if errors.Is(err, errCaptureNotFound) {
			httperr.WriteCode(w, req, http.StatusNotFound, fmt.Errorf("capture '%s' not found or has expired", captureID))
		} else {
			httperr.Write(w, req, err)
		}
		return
	}

	if isRemoteCluster(req) && !h.requireCurrentCapture(w, req, k, name+":"+captureID) {
		return
	}
	view := h.captureRetentionView(req, ns, name)
	if !h.requireCurrentCapture(w, req, k, name+":"+captureID) {
		return
	}
	if view.isExpired(*nc) {
		httperr.WriteCode(w, req, http.StatusNotFound, fmt.Errorf("capture '%s' not found or has expired", captureID))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(captureGetResp{
		CaptureID:          nc.Name,
		UID:                string(nc.UID),
		Phase:              captureWirePhase(nc.Status.Phase),
		ServerName:         name,
		Filter:             captureFilterView(req.Context(), nc),
		MaxDurationSeconds: maxDurationSecondsOf(nc.Spec.MaxDuration),
		MaxSizeBytes:       quantityValue(nc.Spec.MaxSize),
		CreatedAt:          formatTime(nc.CreationTimestamp.Time),
		StartedAt:          formatOptionalTime(nc.Status.StartTime),
		CompletedAt:        formatOptionalTime(nc.Status.CompletionTime),
		BytesWritten:       quantityValue(nc.Status.BytesWritten),
		PacketsWritten:     nc.Status.PacketsWritten,
		ExpiresAt:          view.expiresAt(*nc),
	})
}

type captureDeleteResp struct {
	Deleted                bool   `json:"deleted"`
	CaptureID              string `json:"captureId"`
	FileCleanupUnconfirmed bool   `json:"fileCleanupUnconfirmed,omitempty"`
}

// captureDelete removes a capture CR. Remote files must acknowledge UID-bound
// cleanup first, retaining the CR for retry on an unavailable gateway. Local
// cleanup preserves its existing best-effort behavior.
// DELETE /servers/{name}:capture?id={id}
func (h *captureHandler) captureDelete(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodDelete, ":capture")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	captureID := selectedCaptureID(req)
	auditPath := fmt.Sprintf("/servers/%s:capture", name)
	target := fmt.Sprintf("%s:%s", name, captureID)

	if captureID == "" {
		if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "missing_id", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("id is required"))
		return
	}

	gs, err := captureServer(req.Context(), k, ns, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "server_not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	nc, err := h.resolveCapture(req, k, ns, name, captureID)
	if err != nil {
		if errors.Is(err, errCaptureNotFound) {
			if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, fmt.Errorf("capture '%s' not found", captureID))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	// Require a known terminal phase. An empty phase is an unreconciled Pending
	// capture: the operator could already be starting its writer, even before
	// any file exists for a sidecar cleanup request to find.
	if nc.Status.Phase != kube.CapturePhaseCompleted && nc.Status.Phase != kube.CapturePhaseFailed && nc.Status.Phase != kube.CapturePhaseExpired {
		if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "capture_running", http.StatusConflict) {
			return
		}
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("cannot delete a running capture; stop it first"))
		return
	}

	// Remote cleanup must succeed before CR deletion; both retain the identities
	// observed above so a same-name replacement is never touched. Local cleanup
	// keeps its existing best-effort behavior.
	bound, err := captureTarget(scope.RequestedCluster(req), gs, nc)
	if err != nil {
		if h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "not_found", http.StatusNotFound) {
			http.NotFound(w, req)
		}
		return
	}
	if !h.requireCurrentCapture(w, req, k, target) {
		return
	}
	reason := ""
	if isRemoteCluster(req) {
		if !captureNeverStarted(nc) {
			if err := h.remoteCaptureCleanup(req, bound); err != nil {
				if h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "cleanup_failed", http.StatusServiceUnavailable) {
					httperr.WriteCode(w, req, http.StatusServiceUnavailable, errors.New("capture file cleanup unavailable; capture retained for retry"))
				}
				return
			}
		}
	} else if nc.Annotations[kube.NodeCaptureNamespaceAnnotation] == "" && !captureNeverStarted(nc) && !h.deleteSidecarCaptureFile(req.Context(), bound) {
		reason = "file_cleanup_unconfirmed"
	}
	if !h.requireCurrentCapture(w, req, k, target) {
		return
	}
	deleteErr := deleteCaptureWithUID(req.Context(), k, nc)
	if !isRemoteCluster(req) && apierrors.IsNotFound(deleteErr) {
		deleteErr = nil
	}

	if deleteErr != nil {
		if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, "delete_failed", http.StatusInternalServerError) {
			return
		}
		httperr.Write(w, req, deleteErr)
		return
	}

	// FR-006 names delete among the mandatory audited operations. DELETE is
	// a mutating method, so the generic Middleware's shouldLog also covers
	// this route — but every capture route in this file audits explicitly
	// via auditWriteOrFail regardless, both for consistency and because
	// only the handler knows the capture-scoped Target ("name:id") the
	// generic middleware cannot construct from the URL alone.
	if !h.auditWriteOrFail(w, req, http.MethodDelete, auditPath, target, reason, http.StatusOK) {
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(captureDeleteResp{
		Deleted:                true,
		CaptureID:              captureID,
		FileCleanupUnconfirmed: reason != "",
	})
}

// A reviewed UID is an additional precondition. Stale, empty or duplicate
// selections use the same response as a hidden capture, before any worker
// is contacted or stop request is made.
func (h *captureHandler) resolveCapture(req *http.Request, k *kube.Client, ns, name, captureID string) (*kube.NetworkCapture, error) {
	ctx := req.Context()
	nc, err := k.GetNetworkCapture(ctx, ns, captureID)
	if err != nil {
		return nil, err
	}
	if nc == nil || nc.Name != captureID || nc.Namespace != ns || nc.Spec.ServerRef.Name != name ||
		!permittedCapture(ctx, nc) || !recoveryIdentityMatches(req, "X-Gameplane-Capture-UID", string(nc.UID)) {
		return nil, errCaptureNotFound
	}
	return nc, nil
}

// effectiveTTL resolves the retention window that applies to nc: its own
// TTLSecondsAfterFinished if set and > 0 (captureStart always sets this —
// see the per-server-override resolution there — but the field is optional
// on the wire type and may be zero/nil for legacy captures), falling back
// to the cluster-wide default otherwise. The result is clamped to the
// cluster-configured maximum (per FR-007), mirroring the operator's
// effectiveRetentionSeconds logic. This ensures the API's expiresAt
// timestamp never diverges from when the operator actually expires the
// capture.
func (h *captureHandler) effectiveTTL(nc kube.NetworkCapture) int64 {
	ttl := h.cfg.DefaultRetentionSeconds
	if nc.Spec.TTLSecondsAfterFinished != nil && *nc.Spec.TTLSecondsAfterFinished > 0 {
		ttl = int64(*nc.Spec.TTLSecondsAfterFinished)
	}
	if h.cfg.MaxRetentionSeconds > 0 && ttl > h.cfg.MaxRetentionSeconds {
		ttl = h.cfg.MaxRetentionSeconds
	}
	return ttl
}

// expiryDeadline returns when nc's retention window closes, or the zero
// Time if the capture has not completed yet (a Pending/Running capture has
// no expiry).
func (h *captureHandler) expiryDeadline(nc kube.NetworkCapture) time.Time {
	if nc.Status.CompletionTime == nil || h.effectiveTTL(nc) <= 0 {
		return time.Time{}
	}
	return nc.Status.CompletionTime.Add(time.Duration(h.effectiveTTL(nc)) * time.Second)
}

// expiresAt computes the display-only expiresAt field: completedAt plus
// the capture's own TTL (falling back to the cluster default retention
// when the capture didn't specify one). Empty until the capture has a
// completion time.
func (h *captureHandler) expiresAt(nc kube.NetworkCapture) string {
	deadline := h.expiryDeadline(nc)
	if deadline.IsZero() {
		return ""
	}
	return deadline.UTC().Format(time.RFC3339)
}

// isExpired reports whether nc is unreachable on expiry grounds — either
// because the operator's retention reconciler has already transitioned it
// to phase Expired, or because it is logically past its own retention
// deadline but that reconciler (which runs on an interval, not
// instantaneously) hasn't caught up yet. Checking wall-clock time directly
// here, rather than trusting phase alone, is what makes an expired capture
// inaccessible immediately instead of only after the next GC pass.
func (h *captureHandler) isExpired(nc kube.NetworkCapture) bool {
	if nc.Status.Phase == kube.CapturePhaseExpired {
		return true
	}
	deadline := h.expiryDeadline(nc)
	return !deadline.IsZero() && time.Now().UTC().After(deadline)
}

func filterString(f *string) string {
	if f == nil {
		return ""
	}
	return *f
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func formatOptionalTime(t *metav1.Time) string {
	if t == nil {
		return ""
	}
	return formatTime(t.Time)
}

func quantityValue(q *resource.Quantity) int64 {
	if q == nil {
		return 0
	}
	return q.Value()
}

func maxDurationSecondsOf(d *metav1.Duration) int {
	if d == nil {
		return 0
	}
	return int(d.Seconds())
}
