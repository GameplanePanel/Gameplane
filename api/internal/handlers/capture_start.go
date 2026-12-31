package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/strictjson"
)

type captureStartReq struct {
	Filter                string `json:"filter,omitempty"`
	MaxDurationSeconds    int    `json:"maxDurationSeconds"`
	MaxSizeBytes          int64  `json:"maxSizeBytes"`
	TTLSecondsAfterFinish int64  `json:"ttlSecondsAfterFinished,omitempty"`
}

type captureStartResp struct {
	CaptureID             string `json:"captureId"`
	UID                   string `json:"uid"`
	Phase                 string `json:"phase"`
	ServerName            string `json:"serverName"`
	Filter                string `json:"filter"`
	MaxDurationSeconds    int    `json:"maxDurationSeconds"`
	MaxSizeBytes          int64  `json:"maxSizeBytes"`
	TTLSecondsAfterFinish int64  `json:"ttlSecondsAfterFinished"`
	CreatedAt             string `json:"createdAt"`
	StartedAt             string `json:"startedAt"`
	CompletedAt           string `json:"completedAt"`
	BytesWritten          int64  `json:"bytesWritten"`
	PacketsWritten        int64  `json:"packetsWritten"`
}

// captureStart creates a new NetworkCapture CR and returns it.
// POST /servers/{name}:capture-start
func (h *captureHandler) captureStart(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodPost, ":capture-start")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	auditPath := fmt.Sprintf("/servers/%s:capture-start", name)
	cfg, ok := h.requireCaptureConfig(w, req, ns, name, auditPath)
	if !ok {
		return
	}

	var body captureStartReq
	if !strictjson.DecodeNonNullBody(w, req, &body, 1<<16) {
		if h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "invalid_body", http.StatusBadRequest) {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid request body"))
		}
		return
	}

	if isRemoteCluster(req) {
		if body.MaxDurationSeconds == 0 {
			body.MaxDurationSeconds = cfg.DefaultMaxDurationSecs
		}
		if body.MaxSizeBytes == 0 {
			body.MaxSizeBytes = cfg.DefaultMaxSizeBytes
		}
	}
	// Validate duration range (FR-002). This ceiling is fixed by the
	// contract (rest-api.md), not by the cluster's configurable default —
	// the default only informs what a client might pre-fill.
	if body.MaxDurationSeconds < 1 || body.MaxDurationSeconds > 3600 {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "invalid_duration", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("maxDurationSeconds must be 1..3600"))
		return
	}

	// Validate size range (FR-002), capped by the cluster-configured max.
	if body.MaxSizeBytes < 1 || (cfg.DefaultMaxSizeBytes > 0 && body.MaxSizeBytes > cfg.DefaultMaxSizeBytes) {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "invalid_size", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, fmt.Errorf("maxSizeBytes must be 1..%d", cfg.DefaultMaxSizeBytes))
		return
	}

	// Validate the filter expression (FR-003) before creating any CRD.
	if err := validateFilter(body.Filter); err != nil {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "invalid_filter", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, err)
		return
	}

	// Check the server exists and has capture enabled.
	live, err := k.GetServer(req.Context(), ns, name)
	var gs *kube.GameServer
	if err == nil {
		gs, err = kube.GameServerFrom(live)
	}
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

	b, bound := access.ServerFrom(req.Context())
	backend, allowed := captureWorkloadBackend(req.Context(), k, b.Server.Object)
	if !bound || !allowed || gs == nil || gs.DeletionTimestamp != nil || b.Server.Target.UID != string(gs.UID) ||
		gs.Namespace != ns || gs.Name != name || gs.ResourceVersion == "" {
		h.captureBackendDenied(w, req, name)
		return
	}
	// The operator and the agent write the server's status at any time, for
	// example to mark a capture active, and that changes no permission. Any
	// other change since admission (owner, labels, settings) needs a new
	// review. Never replay a start.
	if b.Server.Object.GetResourceVersion() != gs.ResourceVersion && !onlyServerStatusChanged(b.Server.Object, live) {
		h.captureBackendDenied(w, req, name)
		return
	}
	if !isCaptureEnabled(gs) {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "capture_not_enabled", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("capture is not enabled on this server"))
		return
	}

	// Check no other capture is already Pending/Running (FR-012).
	active, err := h.hasActiveCapture(req.Context(), k, gs, ns, name)
	if err != nil {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "error", http.StatusInternalServerError) {
			return
		}
		httperr.Write(w, req, err)
		return
	}
	if active {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "capture_in_progress", http.StatusConflict) {
			return
		}
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("capture already in progress on this server"))
		return
	}

	// Validate the TTL against the cluster max — never trust the client's
	// requested value directly. When the client omits ttlSecondsAfterFinished,
	// fall back to the GameServer's own RetentionSeconds override
	// (spec.capture.retentionSeconds) if one is set, otherwise the
	// cluster-wide default. Either way the result is still bounded by the
	// cluster maximum below: the per-server field is a per-server *default*,
	// not a per-server cap.
	ttl := body.TTLSecondsAfterFinish
	if ttl == 0 {
		ttl = cfg.DefaultRetentionSeconds
		if gs.Spec.Capture != nil && gs.Spec.Capture.RetentionSeconds != nil {
			ttl = int64(*gs.Spec.Capture.RetentionSeconds)
		}
	}

	// Validate the lower bound (FR-007 / CRD minimum: 60 seconds).
	// This catches both client-supplied and per-server-override values
	// before they reach the operator, so the error is a 400 with actionable
	// feedback rather than a generic CRD admission failure.
	if ttl < 60 {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "ttl_too_small", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest,
			fmt.Errorf("ttlSecondsAfterFinished must be 60..%d", cfg.MaxRetentionSeconds))
		return
	}

	if ttl > cfg.MaxRetentionSeconds {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "ttl_exceeded", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest,
			fmt.Errorf("requested retention %ds exceeds cluster maximum %ds", ttl, cfg.MaxRetentionSeconds))
		return
	}

	// The NetworkCapture CRD stores this as int32 (kubebuilder
	// Maximum=604800 on Spec.TTLSecondsAfterFinished). cfg.MaxRetentionSeconds
	// is an operator-configurable int64 (GAMEPLANE_CAPTURE_MAX_RETENTION) that
	// isn't statically bounded to int32 range, so guard the narrowing
	// conversion below explicitly rather than relying on the comparison above
	// to have done it.
	if ttl > 604800 {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "ttl_exceeded", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest,
			fmt.Errorf("ttlSecondsAfterFinished %d is out of range [60, 604800]", ttl))
		return
	}

	captureID := generateCaptureID()
	var filterPtr *string
	if body.Filter != "" {
		filterPtr = &body.Filter
	}
	maxDuration := &metav1.Duration{Duration: time.Duration(body.MaxDurationSeconds) * time.Second}
	maxSize := resource.NewQuantity(body.MaxSizeBytes, resource.BinarySI)
	ttl32 := int32(ttl)

	if !h.requireCurrentCapture(w, req, k, name) {
		return
	}
	created, err := k.CreateNetworkCapture(req.Context(), ns, captureID, name, gs.UID, filterPtr, maxDuration, maxSize, &ttl32, backend)
	if err != nil {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "create_failed", http.StatusInternalServerError) {
			return
		}
		httperr.Write(w, req, err)
		return
	}

	resp := captureStartResp{
		CaptureID:             created.Name,
		UID:                   string(created.UID),
		Phase:                 captureWirePhase(created.Status.Phase),
		ServerName:            name,
		Filter:                body.Filter,
		MaxDurationSeconds:    body.MaxDurationSeconds,
		MaxSizeBytes:          body.MaxSizeBytes,
		TTLSecondsAfterFinish: ttl,
		CreatedAt:             formatTime(created.CreationTimestamp.Time),
	}

	// Audit the successful creation before writing the response.
	if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, fmt.Sprintf("%s:%s", name, created.Name), "", http.StatusAccepted) {
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(resp)
}

type captureStopReq struct {
	CaptureID string `json:"captureId"`
}

type captureStopResp struct {
	CaptureID      string `json:"captureId"`
	UID            string `json:"uid"`
	Phase          string `json:"phase"`
	ServerName     string `json:"serverName"`
	Filter         string `json:"filter"`
	CreatedAt      string `json:"createdAt"`
	StartedAt      string `json:"startedAt"`
	CompletedAt    string `json:"completedAt"`
	StoppingReason string `json:"stoppingReason,omitempty"`
	BytesWritten   int64  `json:"bytesWritten"`
	PacketsWritten int64  `json:"packetsWritten"`
}

// captureStop requests that a running capture be stopped (the operator
// completes it once the sidecar has stopped; see kube.StopNetworkCapture).
// POST /servers/{name}:capture-stop
func (h *captureHandler) captureStop(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodPost, ":capture-stop")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	auditPath := fmt.Sprintf("/servers/%s:capture-stop", name)

	var body captureStopReq
	if !strictjson.DecodeNonNullBody(w, req, &body, 1<<16) {
		if h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "invalid_body", http.StatusBadRequest) {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid request body"))
		}
		return
	}

	if body.CaptureID == "" {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "missing_id", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("captureId is required"))
		return
	}
	target := fmt.Sprintf("%s:%s", name, body.CaptureID)

	nc, err := h.resolveCapture(req, k, ns, name, body.CaptureID)
	if err != nil {
		if errors.Is(err, errCaptureNotFound) {
			if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, target, "not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, fmt.Errorf("capture '%s' not found", body.CaptureID))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, target, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	// A newly created CR has no phase until its first operator status write.
	if nc.Status.Phase != "" && nc.Status.Phase != kube.CapturePhasePending && nc.Status.Phase != kube.CapturePhaseRunning {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, target, "not_running", http.StatusConflict) {
			return
		}
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("capture is not running"))
		return
	}

	// Requests the stop only (F-259): the operator stops the sidecar and
	// then sets phase=Completed, so the response normally still reports
	// Pending/Running. A repeat stop while the operator has not caught up
	// yet is an idempotent no-op that returns 200 again.
	stopped, err := stopAuthorizedCapture(req.Context(), k, nc)
	if errors.Is(err, errScopeDenied) {
		h.captureBackendDenied(w, req, target)
		return
	}
	if err != nil {
		if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, target, "stop_failed", http.StatusInternalServerError) {
			return
		}
		httperr.Write(w, req, err)
		return
	}

	resp := captureStopResp{
		CaptureID:      stopped.Name,
		UID:            string(stopped.UID),
		Phase:          captureWirePhase(stopped.Status.Phase),
		ServerName:     name,
		Filter:         captureFilterView(req.Context(), stopped),
		CreatedAt:      formatTime(stopped.CreationTimestamp.Time),
		StartedAt:      formatOptionalTime(stopped.Status.StartTime),
		CompletedAt:    formatOptionalTime(stopped.Status.CompletionTime),
		StoppingReason: "user_requested",
		BytesWritten:   quantityValue(stopped.Status.BytesWritten),
		PacketsWritten: stopped.Status.PacketsWritten,
	}

	if !h.auditWriteOrFail(w, req, http.MethodPost, auditPath, target, "", http.StatusOK) {
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// hasActiveCapture reports whether this GameServer already has a
// Pending/Running capture. It checks the fast path (status.capture.active
// Capture, maintained by the operator) but falls back to scanning the
// server's own NetworkCaptures — the status field is eventually consistent
// (populated by the operator's reconciler), so relying on it alone would
// let a second capture-start race in before that field catches up.
//
// This is a best-effort convenience check only, not the authoritative
// concurrency lock: two concurrent POSTs can both observe hasActiveCapture
// == false and both pass this gate before either has created its
// NetworkCapture CR, since there is no compare-and-swap between this read
// and CreateNetworkCapture below. The real lock — the one that guarantees
// exactly one Running capture per GameServer — lives in
// NetworkCaptureReconciler's Pending→Running transition
// (operator/internal/controller/networkcapture_controller.go), which lists
// every Pending/Running NetworkCapture for the server and keeps only the
// earliest-created one, failing the rest with reason
// "capture_already_in_progress". This check exists purely so the common
// case (no race) gets a fast, CR-free 409 instead of a create-then-fail
// round trip.
func (h *captureHandler) hasActiveCapture(ctx context.Context, k *kube.Client, gs *kube.GameServer, ns, name string) (bool, error) {
	if gs.Status.Capture != nil && gs.Status.Capture.ActiveCapture != nil && *gs.Status.Capture.ActiveCapture != "" {
		return true, nil
	}
	captures, err := k.ListNetworkCaptures(ctx, ns, name)
	if err != nil {
		return false, err
	}
	for _, c := range captures {
		if b, bound := access.ServerFrom(ctx); !bound || !(rbac.CaptureDuty{Node: true, Server: true}).Allows(b.Server.Target, &c) {
			continue
		}
		if c.Status.Phase == "" || c.Status.Phase == kube.CapturePhasePending || c.Status.Phase == kube.CapturePhaseRunning {
			return true, nil
		}
	}
	return false, nil
}

// generateCaptureID mints a "cap-<8 hex chars>" identifier, matching the
// shape used throughout the contract's examples. crypto/rand failing means
// the OS CSPRNG is broken, which every other ID generator in this codebase
// (auth/sessions.go, db/shares.go) also treats as unrecoverable.
func generateCaptureID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand: " + err.Error())
	}
	return "cap-" + hex.EncodeToString(b)
}

// maxFilterLength mirrors NetworkCaptureSpec.Filter's own CRD validation
// (operator/api/v1alpha1/networkcapture_types.go: MaxLength=1024) so an
// over-length filter 400s at the API tier instead of failing CRD admission
// after being echoed back to the client.
const maxFilterLength = 1024

// filterAllowedChars is the character set a pcap-filter(7) expression can
// legitimately use: identifiers, numbers, whitespace, and the small
// punctuation set the grammar's operators are built from.
const filterAllowedChars = " ._-:/()[]<>=!&|"

// validateFilter performs the API-tier syntactic check FR-003 requires
// ("invalid filter expressions MUST be rejected before the capture
// starts"). It intentionally does not attempt a full pcap-filter(7)
// grammar/BPF compile: the only pure-Go compiler for that
// (packetcap/go-pcap/filter) has no tagged release (research.md's "Open
// Risks" #1 — only a pseudo-version resolves from the module proxy) and is
// not part of this module's dependency graph. Pulling in an unverifiable,
// untagged third-party dependency here — without the ability to build and
// confirm the change compiles — would repeat the exact fabricated/unverified
// API risk this rework exists to eliminate. Instead this rejects the
// shapes that can never be a valid pcap-filter expression: empty-after-
// validation is skipped (empty means "no filter", the default applies),
// over-length, and characters pcap-filter syntax never uses.
func validateFilter(filter string) error {
	if filter == "" {
		return nil
	}
	if len(filter) > maxFilterLength {
		return fmt.Errorf("invalid filter: exceeds maximum length of %d characters", maxFilterLength)
	}
	for _, r := range filter {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune(filterAllowedChars, r):
		default:
			return fmt.Errorf("invalid filter: unexpected character %q", r)
		}
	}
	return nil
}
