package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"

	"k8s.io/apimachinery/pkg/util/validation"
)

// CaptureClient speaks to the capture sidecar's :9091 HTTPS endpoints.
// It follows the same mTLS pattern as the agent Client.
type CaptureClient struct {
	http *http.Client
	// Disabled is true when no mTLS material was configured.
	Disabled bool
}

// NewCaptureClient builds an mTLS-configured CaptureClient from an existing agent Client.
// Reuse the mTLS transport, but never let a redirect change the capture target.
func NewCaptureClient(agent *Client) *CaptureClient {
	if agent == nil || agent.Disabled || agent.http == nil {
		return &CaptureClient{Disabled: true}
	}
	client := *agent.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &CaptureClient{http: &client}
}

// ErrCaptureClientDisabled indicates that the operator has no mTLS material.
// A previous operator instance may already have started a capture. Never
// report a start, stop or file deletion that the sidecar did not confirm.
var ErrCaptureClientDisabled = errors.New("capture sidecar client disabled")

// HTTPError records a non-2xx HTTP status returned by the capture sidecar.
type HTTPError struct {
	Op         string
	StatusCode int
	Body       string
}

// Error formats the HTTP error with operation, status code, and response body.
func (e *HTTPError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("capture sidecar: %s: status %d: %s", e.Op, e.StatusCode, e.Body)
	}
	return fmt.Sprintf("capture sidecar: %s: status %d", e.Op, e.StatusCode)
}

// IsTransientError reports whether err indicates a temporary failure communicating
// with the capture sidecar (such as a network dial error, timeout, connection refusal,
// or 5xx server error) that is worth retrying. 4xx HTTP client errors (e.g. 400 Bad Request
// or 409 Conflict) are considered permanent, and so is 507 Insufficient Storage: the
// capture sidecar returns it when a start would push the volume past its retention
// budget (F-187), a condition that will not resolve within a single reconcile's retry
// window, so retrying it just repeats a directory scan for no benefit.
func IsTransientError(err error) bool {
	if err == nil || errors.Is(err, ErrCaptureClientDisabled) {
		return false
	}
	var httpErr *HTTPError
	if errors.As(err, &httpErr) {
		if httpErr.StatusCode == http.StatusInsufficientStorage {
			return false
		}
		return httpErr.StatusCode >= 500 || httpErr.StatusCode == http.StatusTooManyRequests
	}
	return true
}

// sidecarURL builds the in-cluster URL for a given GameServer's capture sidecar,
// via the dedicated `<gs>-agent` ClusterIP Service. The sidecar listens on port 9091.
func sidecarURL(namespace, server, path string) string {
	return fmt.Sprintf("https://%s-agent.%s.svc.cluster.local:9091%s", server, namespace, path)
}

// startCaptureRequest is the body sent to POST /captures/{id}/start.
type startCaptureRequest struct {
	ServerUID          string  `json:"serverUID"`
	CaptureUID         string  `json:"captureUID"`
	Filter             *string `json:"filter,omitempty"`
	MaxDurationSeconds int64   `json:"maxDurationSeconds"`
	MaxSizeBytes       int64   `json:"maxSizeBytes"`
}

// startCaptureResponse is returned by POST /captures/{id}/start.
type startCaptureResponse struct {
	Status         string `json:"status"`
	CaptureID      string `json:"captureId"`
	StartedAt      string `json:"startedAt"`
	BytesWritten   int64  `json:"bytesWritten"`
	PacketsWritten int64  `json:"packetsWritten"`
}

// StartCapture calls POST /captures/{id}/start on the sidecar.
func (c *CaptureClient) StartCapture(
	ctx context.Context,
	namespace, server, captureID, serverUID, captureUID string,
	filter *string,
	maxDurationSeconds, maxSizeBytes int64,
) error {
	if c.Disabled {
		return ErrCaptureClientDisabled
	}
	if err := validateCaptureIdentity(namespace, server, captureID, serverUID, captureUID); err != nil {
		return err
	}

	body := startCaptureRequest{
		ServerUID:          serverUID,
		CaptureUID:         captureUID,
		Filter:             filter,
		MaxDurationSeconds: maxDurationSeconds,
		MaxSizeBytes:       maxSizeBytes,
	}

	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("capture sidecar: marshal start request: %w", err)
	}

	url := sidecarURL(namespace, server, fmt.Sprintf("/captures/%s/start", captureID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("capture sidecar: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	req.Header.Set("X-Gameplane-Server-UID", serverUID)
	req.Header.Set("X-Gameplane-Capture-UID", captureUID)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("capture sidecar: start capture: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))

	if resp.StatusCode != http.StatusOK {
		return &HTTPError{Op: "start capture", StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	var respParsed startCaptureResponse
	if len(respBody) > 0 {
		if err := json.Unmarshal(respBody, &respParsed); err != nil {
			return fmt.Errorf("capture sidecar: start capture: decode response: %w", err)
		}
	}

	return nil
}

// stopCaptureRequest is the body sent to POST /captures/{id}/stop.
type stopCaptureRequest struct {
	Reason string `json:"reason"`
}

// StopCapture calls POST /captures/{id}/stop on the sidecar.
func (c *CaptureClient) StopCapture(
	ctx context.Context,
	namespace, server, captureID, serverUID, captureUID string,
) error {
	if c.Disabled {
		return ErrCaptureClientDisabled
	}
	if err := validateCaptureIdentity(namespace, server, captureID, serverUID, captureUID); err != nil {
		return err
	}

	body := stopCaptureRequest{Reason: "user_requested"}
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("capture sidecar: marshal stop request: %w", err)
	}

	url := sidecarURL(namespace, server, fmt.Sprintf("/captures/%s/stop", captureID))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyJSON))
	if err != nil {
		return fmt.Errorf("capture sidecar: create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	req.Header.Set("X-Gameplane-Server-UID", serverUID)
	req.Header.Set("X-Gameplane-Capture-UID", captureUID)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("capture sidecar: stop capture: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))

	if resp.StatusCode != http.StatusOK {
		return &HTTPError{Op: "stop capture", StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	return nil
}

// getCaptureStatusResponse is returned by GET /captures/{id}/status.
type getCaptureStatusResponse struct {
	CaptureID      string `json:"captureId"`
	Status         string `json:"status"`
	StartedAt      string `json:"startedAt"`
	CompletedAt    string `json:"completedAt"`
	StoppingReason string `json:"stoppingReason"`
	BytesWritten   int64  `json:"bytesWritten"`
	PacketsWritten int64  `json:"packetsWritten"`
}

// GetCaptureStatus calls GET /captures/{id}/status on the sidecar.
// Returns the status phase, packet count, byte count, message, and error.
func (c *CaptureClient) GetCaptureStatus(
	ctx context.Context,
	namespace, server, captureID, serverUID, captureUID string,
) (string, int64, int64, string, error) {
	if c.Disabled {
		return "unknown", 0, 0, "", ErrCaptureClientDisabled
	}
	if err := validateCaptureIdentity(namespace, server, captureID, serverUID, captureUID); err != nil {
		return "", 0, 0, "", err
	}

	url := sidecarURL(namespace, server, fmt.Sprintf("/captures/%s/status", captureID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", 0, 0, "", fmt.Errorf("capture sidecar: create request: %w", err)
	}

	req.Header.Set("X-Gameplane-Server-UID", serverUID)
	req.Header.Set("X-Gameplane-Capture-UID", captureUID)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", 0, 0, "", fmt.Errorf("capture sidecar: get status: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))

	if resp.StatusCode != http.StatusOK {
		return "", 0, 0, "", &HTTPError{Op: "get status", StatusCode: resp.StatusCode, Body: string(respBody)}
	}

	var respParsed getCaptureStatusResponse
	if err := json.Unmarshal(respBody, &respParsed); err != nil {
		return "", 0, 0, "", fmt.Errorf("capture sidecar: get status: decode response: %w", err)
	}

	message := fmt.Sprintf("capture %s, packets=%d, bytes=%d", respParsed.Status, respParsed.PacketsWritten, respParsed.BytesWritten)

	return respParsed.Status, respParsed.PacketsWritten, respParsed.BytesWritten, message, nil
}

var captureUIDPattern = regexp.MustCompile(`^[a-zA-Z0-9-]{1,128}$`)

func validateCaptureIdentity(namespace, server, captureID, serverUID, captureUID string) error {
	if !captureUIDPattern.MatchString(serverUID) || !captureUIDPattern.MatchString(captureUID) ||
		len(captureID) > 64 || len(validation.IsDNS1123Subdomain(captureID)) != 0 ||
		len(validation.IsDNS1123Subdomain(server)) != 0 || len(validation.IsDNS1123Label(namespace)) != 0 {
		return errors.New("capture sidecar: incomplete or invalid identity")
	}
	return nil
}

// DeleteCaptureFile uses the same UID-bound file route as the panel. Only
// 204 (deleted) and 410 (already absent) confirm the identity-aware request.
// A 404 can be an old sidecar without this route and must remain retryable.
func (c *CaptureClient) DeleteCaptureFile(
	ctx context.Context,
	namespace, server, captureID, serverUID, captureUID string,
) error {
	if c.Disabled {
		return ErrCaptureClientDisabled
	}

	if err := validateCaptureIdentity(namespace, server, captureID, serverUID, captureUID); err != nil {
		return err
	}
	url := sidecarURL(namespace, server, fmt.Sprintf("/v1/targets/%s/captures/%s/uids/%s/file", serverUID, captureID, captureUID))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("capture sidecar: create request: %w", err)
	}

	req.Header.Set("X-Gameplane-Server-UID", serverUID)
	req.Header.Set("X-Gameplane-Capture-UID", captureUID)
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("capture sidecar: delete capture %s: %w", captureID, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))

	if len(resp.Header.Values("Upgrade")) > 0 {
		return errors.New("capture sidecar: unexpected upgrade response")
	}
	switch resp.StatusCode {
	case http.StatusNoContent, http.StatusGone:
		return nil
	case http.StatusConflict:
		// 409: capture is still running, return a distinguishable error
		return fmt.Errorf("capture sidecar: delete capture %s: capture still running", captureID)
	default:
		// Other errors: wrap with status code and body
		return &HTTPError{Op: fmt.Sprintf("delete capture %s", captureID), StatusCode: resp.StatusCode, Body: string(respBody)}
	}
}
