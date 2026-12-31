package handlers

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/workerconn"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	"github.com/GameplanePanel/gameplane/pki"
)

// CaptureConfig holds cluster-wide capture defaults and limits.
type CaptureConfig struct {
	// FeatureEnabled gates whether the network capture feature is turned
	// on cluster-wide (mirrors the operator's --capture-enabled flag,
	// operator/cmd/main.go). When false, POST .../:capture-enable
	// returns 501 rather than patching spec.capture.enabled — a
	// deliberate operator configuration choice, not a server failure.
	FeatureEnabled bool
	// GatewayNamespace is the central namespace containing enrolled gateway credentials.
	GatewayNamespace string
	// Caller holds the API's own certificate for its calls to capture
	// sidecars. With it the certificate paths are not used.
	Caller *pki.ServerCaller

	DefaultRetentionSeconds int64
	MaxRetentionSeconds     int64
	DefaultMaxDurationSecs  int
	DefaultMaxSizeBytes     int64
}

// MountCapture wires capture endpoints: enable, disable, start, stop,
// list, get, download, and delete.
// cfg contains cluster-wide capture defaults and limits.
// The mTLS cert paths are used to authenticate to the capture sidecar's :9091 endpoint.
func MountCapture(r chi.Router, reg *kube.Registry, auditor *audit.Auditor, cfg CaptureConfig, agentCABundle, agentClientCert, agentClientKey string) {
	var tlsClient *http.Client
	if cfg.Caller != nil {
		tlsClient = callerHTTPClient(cfg.Caller)
	} else if agentCABundle != "" && agentClientCert != "" && agentClientKey != "" {
		tlsClient = buildAgentHTTPClient(agentCABundle, agentClientCert, agentClientKey)
	}

	h := &captureHandler{
		reg:       reg,
		auditor:   auditor,
		cfg:       cfg,
		tlsClient: tlsClient,
	}
	if cfg.GatewayNamespace != "" {
		h.gateway = ws.NewCaptureGatewayClient(reg, cfg.GatewayNamespace)
	}
	r.Post("/servers/{name}:capture-enable", h.captureEnable)
	r.Post("/servers/{name}:capture-disable", h.captureDisable)
	r.Post("/servers/{name}:capture-node-enable", h.captureNodeEnable)
	r.Post("/servers/{name}:capture-node-disable", h.captureNodeDisable)
	r.Post("/servers/{name}:capture-start", h.captureStart)
	r.Post("/servers/{name}:capture-stop", h.captureStop)
	r.Get("/servers/{name}:captures", h.captureList)
	r.Get("/servers/{name}:capture", h.captureGet)
	r.Get("/servers/{name}:capture-file", h.captureDownload)
	r.Delete("/servers/{name}:capture", h.captureDelete)
}

type captureHandler struct {
	reg       *kube.Registry
	auditor   *audit.Auditor
	cfg       CaptureConfig
	tlsClient *http.Client
	gateway   captureGateway
}

// errCaptureNotFound is a sentinel distinguishing "no such capture, or it
// belongs to a different server" from a real Kubernetes API failure, so
// callers can tell a 404 apart from a 500 without string-matching errors.
var errCaptureNotFound = errors.New("capture not found")

// captureDownload downloads the capture file from the sidecar.
// GET /servers/{name}:capture-file?id={id}
//
// Both the direct sidecar and registered gateway require the immutable
// server and capture identities.
func (h *captureHandler) captureDownload(w http.ResponseWriter, req *http.Request) {
	k, ok := h.captureCluster(w, req, http.MethodGet, ":capture-file")
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	captureID := selectedCaptureID(req)
	auditPath := fmt.Sprintf("/servers/%s:capture-file", name)
	target := fmt.Sprintf("%s:%s", name, captureID)

	if captureID == "" {
		if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "missing_id", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("id is required"))
		return
	}

	gs, err := captureServer(req.Context(), k, ns, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "server_not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	// The upstream host is built from the resolved GameServer object's own
	// identity (gs.Name/gs.Namespace, populated from the Kubernetes API
	// response), not by re-reading the raw request values a second time —
	// see newValidatedHost below for why this matters for gosec's SSRF taint
	// analysis (G704).
	host, ok := newValidatedHost(gs.Name, gs.Namespace)
	if !ok {
		if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "invalid_host", http.StatusBadRequest) {
			return
		}
		httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid namespace or pod name"))
		return
	}

	nc, err := h.resolveCapture(req, k, ns, name, captureID)
	if err != nil {
		if errors.Is(err, errCaptureNotFound) {
			if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "not_found", http.StatusNotFound) {
				return
			}
			httperr.WriteCode(w, req, http.StatusNotFound, fmt.Errorf("capture '%s' not found or has expired", captureID))
		} else {
			if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "error", http.StatusInternalServerError) {
				return
			}
			httperr.Write(w, req, err)
		}
		return
	}

	// Checked before the phase branch below: a Completed capture past its own
	// TTL is logically expired even while the operator's GC reconciler (which
	// runs on an interval, not instantaneously) hasn't yet flipped its phase
	// to Expired. Gating on wall-clock time here, not just phase, closes that
	// window — the capture is inaccessible the moment it crosses its
	// retention deadline, not merely after GC catches up.
	// The remote gateway applies its own site's retention defaults and maximum.
	if nc.Status.Phase == kube.CapturePhaseExpired || (!isRemoteCluster(req) && (h.isExpired(*nc) ||
		nc.Status.Phase == kube.CapturePhaseCompleted && h.expiryDeadline(*nc).IsZero())) {
		if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "expired", http.StatusNotFound) {
			return
		}
		httperr.WriteCode(w, req, http.StatusNotFound, fmt.Errorf("capture '%s' not found or has expired", captureID))
		return
	}

	if nc.Status.Phase != kube.CapturePhaseCompleted {
		if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "not_completed", http.StatusConflict) {
			return
		}
		httperr.WriteCode(w, req, http.StatusConflict, errors.New("capture is still running or has failed"))
		return
	}

	if !h.requireCurrentCapture(w, req, k, target) {
		return
	}
	// FR-006: the audit write happens BEFORE any response byte (including
	// WriteHeader) reaches the client — a failed audit write aborts the
	// download outright rather than letting an unaudited file stream
	// through to the caller. This first row necessarily records intent
	// (StatusOK), not the outcome: the sidecar hasn't been contacted yet.
	if !h.auditWriteOrFail(w, req, http.MethodGet, auditPath, target, "", http.StatusOK) {
		return
	}

	if !h.requireCurrentCapture(w, req, k, target) {
		return
	}
	// Stream from sidecar over mTLS. If the proxy did not actually succeed,
	// correct the record above with a second row carrying the real status —
	// the response is already committed by then, so this can only append to
	// the trail, not gate it (that gate already happened above, per FR-006).
	var status int
	if isRemoteCluster(req) {
		status = h.remoteCaptureDownload(w, req, gs, nc)
	} else {
		if _, _, node, _ := kube.NodeCaptureService(nc); node {
			status = h.proxyNodeCaptureDownload(w, req, gs, nc)
		} else {
			bound, err := captureTarget(scope.RequestedCluster(req), gs, nc)
			if err != nil {
				http.NotFound(w, req)
				status = http.StatusNotFound
			} else {
				status = h.proxyFileDownload(w, req, host, bound)
			}
		}
	}
	if status < http.StatusOK || (status >= http.StatusMultipleChoices && status != http.StatusNotModified) {
		// A disconnect must not also erase the corrective audit outcome.
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 5*time.Second)
		defer cancel()
		// The response has been sent. WriteSync reports any missing correction.
		_ = h.auditor.WriteSync(auditCtx, http.MethodGet, auditPath, target, "download_failed", status)
	}
}

// validatedHost is an in-cluster "host:port" authority that can only be
// produced by newValidatedHost. Threading this type through the URL
// construction below — instead of the raw namespace/name strings — makes
// "already validated as a DNS-1123 label" a fact carried by the value's
// type, not just something the reader has to trust happened earlier in the
// function.
type validatedHost string

// newValidatedHost builds the capture sidecar's in-cluster Service DNS name
// (<gs>-agent.<ns>.svc.cluster.local:9091), or reports ok=false if either
// name or ns is not a valid DNS-1123 label. Both must be validated before
// any URL is built from them, to prevent SSRF injection.
func newValidatedHost(name, ns string) (host validatedHost, ok bool) {
	if !isDNS1123Label(name) || !isDNS1123Label(ns) {
		return "", false
	}
	return validatedHost(fmt.Sprintf("%s-agent.%s.svc.cluster.local:9091", name, ns)), true
}

// proxyFileDownload streams the capture file from the sidecar's :9091
// endpoint. host must come from newValidatedHost — the DNS-1123 checks are
// not repeated here, since the type itself is the evidence they already ran.
// It returns the status actually written to the client, so the caller can
// correct the FR-006 audit row (written before the proxy ran, and so
// necessarily optimistic) with what really happened.
func (h *captureHandler) proxyFileDownload(w http.ResponseWriter, req *http.Request, host validatedHost, bound gatewayprotocol.CaptureTarget) int {
	if !rbac.CaptureDownloadAdmitted(req, bound) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return http.StatusForbidden
	}
	if h.tlsClient == nil {
		httperr.WriteCode(w, req, http.StatusServiceUnavailable, errors.New("agent mTLS not configured"))
		return http.StatusServiceUnavailable
	}

	// Construct URL using url.URL (never string concatenation) from the
	// pre-validated host.
	u := &url.URL{
		Scheme: "https",
		Host:   string(host),
		Path:   bound.SidecarPath(),
	}

	resp, err := h.getCaptureFile(req, u.String())
	if err != nil {
		return writeCaptureFetchError(w, req, err)
	}
	defer func() { _ = resp.Body.Close() }()

	return streamCaptureResponse(w, req, resp, bound)
}

// getCaptureFile sends the download GET for target to a capture sidecar or
// node capture service. The request carries the caller's context, so a client
// disconnect cancels the upstream fetch, and only the headers the sidecar
// consumes — never the caller's Cookie/Authorization/CSRF material. A refused
// or timed-out dial is retried for a short window (workerconn.Do): the client
// dials with workerconn.DialTimeout, so one dropped connection attempt would
// otherwise fail the whole download.
func (h *captureHandler) getCaptureFile(req *http.Request, target string) (*http.Response, error) {
	return workerconn.Do(req.Context(), h.tlsClient.Do, func(ctx context.Context, _ io.Reader) (*http.Request, error) {
		up, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, fmt.Errorf("build capture download request: %w", err)
		}
		copyProxyHeaders(up.Header, req.Header)
		return up, nil
	}, nil)
}

// writeCaptureFetchError answers a failed getCaptureFile and returns the
// status it wrote: 500 when the request could not be built, else the gateway
// status for the transport failure.
func writeCaptureFetchError(w http.ResponseWriter, req *http.Request, err error) int {
	if errors.Is(err, workerconn.ErrBuildRequest) {
		httperr.Write(w, req, err)
		return http.StatusInternalServerError
	}
	return writeUpstreamError(w, req, err)
}

// Local cleanup is best effort. A missing route or mismatched identity is
// not proof of absence, and must never trigger a name-only retry.
func (h *captureHandler) deleteSidecarCaptureFile(ctx context.Context, bound gatewayprotocol.CaptureTarget) bool {
	host, ok := newValidatedHost(bound.Name, bound.Namespace)
	if !ok || h.tlsClient == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	u := url.URL{Scheme: "https", Host: string(host), Path: bound.SidecarPath()}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u.String(), nil)
	if err != nil {
		return false
	}
	resp, err := h.tlsClient.Do(req)
	if err != nil {
		slog.Warn("capture file cleanup unavailable", "capture", bound.Capture)
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	return len(resp.Header.Values("Upgrade")) == 0 && (resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusGone)
}

// writeUpstreamError maps transport-level failures to gateway statuses and
// returns the status it wrote.
func writeUpstreamError(w http.ResponseWriter, req *http.Request, err error) int {
	status := http.StatusBadGateway
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		status = http.StatusGatewayTimeout
	}
	httperr.WriteCode(w, req, status, errors.New("capture sidecar is unreachable"))
	return status
}

// auditWriteOrFail records an audit event and reports whether the caller
// may go on to write its own response. Per FR-006 ("audit events MUST be
// written before the operation response is returned"), a failed audit
// write is not survivable here: this writes a generic 500 itself and
// returns false, and every call site must return immediately without
// writing anything else.
func (h *captureHandler) auditWriteOrFail(w http.ResponseWriter, req *http.Request, method, path, target, reason string, status int) bool {
	if h.auditor == nil {
		httperr.WriteCode(w, req, http.StatusInternalServerError, errors.New("audit unavailable"))
		return false
	}
	if err := h.auditor.WriteSync(req.Context(), method, path, target, reason, status); err != nil {
		httperr.WriteCode(w, req, http.StatusInternalServerError, errors.New("audit write failed"))
		return false
	}
	// This row is the request's audit record; stop audit.Middleware adding a
	// second, less detailed one for the same request.
	audit.MarkRecorded(req.Context())
	return true
}

// captureServerUnreadable audits and answers a capture request whose
// GameServer could not be read: 404 when it does not exist.
func (h *captureHandler) captureServerUnreadable(w http.ResponseWriter, req *http.Request, auditPath, name string, err error) {
	if apierrors.IsNotFound(err) {
		if h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "server_not_found", http.StatusNotFound) {
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("not found"))
		}
		return
	}
	if h.auditWriteOrFail(w, req, http.MethodPost, auditPath, name, "error", http.StatusInternalServerError) {
		httperr.Write(w, req, err)
	}
}

// callerHTTPClient is the client for file transfers from per-server parts. It
// has no overall timeout: a transfer may take hours.
func callerHTTPClient(caller *pki.ServerCaller) *http.Client {
	return &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     caller.Transport(),
	}
}

// buildAgentHTTPClient constructs an HTTP client configured with mTLS for agent communication.
// It follows the same pattern as ws/dialer.go's agentTLSConfig, loading the CA bundle and
// client cert/key from files.
func buildAgentHTTPClient(caBundle, clientCert, clientKey string) *http.Client {
	tlsCfg := &tls.Config{}

	// Load and configure CA bundle for server verification
	if caBundle != "" {
		// caBundle is operator configuration (a CLI flag / mounted secret
		// path from api/cmd/main.go's --agent-ca-bundle), not user input;
		// filepath.Clean here mirrors ws/dialer.go's agentTLSConfig, which
		// loads the identical CA bundle for the same mTLS purpose.
		caCert, err := os.ReadFile(filepath.Clean(caBundle))
		if err != nil {
			slog.Error("failed to read CA bundle", "path", caBundle, "err", err)
			return nil
		}
		caCertPool := x509.NewCertPool()
		if !caCertPool.AppendCertsFromPEM(caCert) {
			slog.Error("failed to parse CA bundle", "path", caBundle)
			return nil
		}
		tlsCfg.RootCAs = caCertPool
	}

	// Load client certificate and key for mTLS
	if clientCert != "" && clientKey != "" {
		cert, err := tls.LoadX509KeyPair(clientCert, clientKey)
		if err != nil {
			slog.Error("failed to load client cert/key", "cert", clientCert, "key", clientKey, "err", err)
			return nil
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}

	return &http.Client{
		Timeout:       0,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			TLSClientConfig: tlsCfg,
			// Without a dial timeout a dropped connection attempt hangs for
			// the kernel's connect timeout (about two minutes).
			DialContext: (&net.Dialer{Timeout: workerconn.DialTimeout}).DialContext,
		},
	}
}

// ---------- kube-layer wiring ----------

// isCaptureEnabled reports whether spec.capture.enabled is set on the GameServer.
func isCaptureEnabled(gs *kube.GameServer) bool {
	return gs.Spec.Capture != nil && gs.Spec.Capture.Enabled
}
