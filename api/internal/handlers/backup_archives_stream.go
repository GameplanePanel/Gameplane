package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/workerconn"
)

// awaitExport polls the export until the worker is Ready. It returns the
// Ready export, or nil with a reason and the client-facing message when the
// export cannot serve bytes. A nil export with a nil message and a nil error
// means the client disconnected first. Polling respects ctx.
func (h *backupArchiveHandler) awaitExport(ctx context.Context, k *kube.Client, ns string, created *kube.BackupExport) (*kube.BackupExport, string, *httperr.Message, error) {
	name := created.Name
	deadline := time.NewTimer(h.startTimeout)
	defer deadline.Stop()
	ticker := time.NewTicker(h.pollInterval)
	defer ticker.Stop()
	for {
		exp, err := k.GetBackupExport(ctx, ns, name)
		if err != nil {
			if ctx.Err() != nil {
				return nil, "client_disconnected", nil, nil
			}
			return nil, "error", nil, err
		}
		if exp == nil {
			return nil, "error", nil, fmt.Errorf("backup export %s disappeared", name)
		}
		if exp.UID == "" || exp.UID != created.UID || exp.DeletionTimestamp != nil ||
			exp.Spec.BackupUID != created.Spec.BackupUID || exp.Spec.BackupRef.Name != created.Spec.BackupRef.Name ||
			exp.Spec.Format != created.Spec.Format {
			return nil, "export_changed", messages.New("server.backup.download.failed", nil), nil
		}
		switch exp.Status.Phase {
		case kube.BackupExportPhaseReady:
			return exp, "", nil, nil
		case kube.BackupExportPhaseFailed, kube.BackupExportPhaseExpired:
			slog.Warn("backup download: export failed", "export", name, "message", exp.Status.Message)
			return nil, "export_failed", messages.New("server.backup.download.failed", nil), nil
		}
		select {
		case <-ctx.Done():
			return nil, "client_disconnected", nil, nil
		case <-deadline.C:
			return nil, "start_timeout", messages.New("server.backup.download.start_timeout", nil), nil
		case <-ticker.C:
		}
	}
}

// backupPhaseSucceeded is the Backup phase a download requires; it mirrors
// operator/api/v1alpha1's BackupPhaseSucceeded.
const backupPhaseSucceeded = "Succeeded"

// openArchive opens the worker's archive stream, locally over mTLS or
// through the cluster gateway for a remote cluster. On error it returns the
// HTTP status to report.
func (h *backupArchiveHandler) openArchive(req *http.Request, k *kube.Client, ns string, src *backupSource, exp *kube.BackupExport) (*http.Response, int, error) {
	if isRemoteCluster(req) {
		return h.openRemote(req, k, ns, src, exp)
	}
	return h.openLocal(req, ns, exp)
}

func (h *backupArchiveHandler) openLocal(req *http.Request, ns string, exp *kube.BackupExport) (*http.Response, int, error) {
	if h.tlsClient == nil {
		return nil, http.StatusServiceUnavailable, errors.New("agent mTLS not configured")
	}
	uid := string(exp.UID)
	host, ok := newBackupExportHost(exp.Status.ServiceName, ns)
	if !ok || uid == "" || strings.ContainsAny(uid, "/?#") {
		return nil, http.StatusBadGateway, errors.New("backup export has an invalid worker address")
	}
	target := h.exportURL(host, uid).String()
	resp, err := workerconn.Do(req.Context(), h.tlsClient.Do, func(rctx context.Context, _ io.Reader) (*http.Request, error) {
		upReq, err := http.NewRequestWithContext(rctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, fmt.Errorf("build backup export request: %w", err)
		}
		return upReq, nil
	}, nil)
	if errors.Is(err, workerconn.ErrBuildRequest) {
		return nil, http.StatusInternalServerError, err
	}
	if err != nil {
		return nil, backupUpstreamStatus(err), fmt.Errorf("backup archive worker is unreachable: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, http.StatusBadGateway, fmt.Errorf("backup archive worker returned %s", http.StatusText(resp.StatusCode))
	}
	return resp, http.StatusOK, nil
}

func (h *backupArchiveHandler) openRemote(req *http.Request, k *kube.Client, ns string, src *backupSource, exp *kube.BackupExport) (*http.Response, int, error) {
	if h.gateway == nil {
		return nil, http.StatusServiceUnavailable, errors.New("agent gateway not configured")
	}
	gs, err := k.GetGameServer(req.Context(), ns, src.backup.Spec.ServerRef.Name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, http.StatusNotFound, errors.New("not found")
		}
		return nil, http.StatusInternalServerError, fmt.Errorf("load game server for backup export: %w", err)
	}
	if gs.DeletionTimestamp != nil || src.backup.ServerUID != "" && src.backup.ServerUID != string(gs.UID) {
		return nil, http.StatusNotFound, errors.New("not found")
	}
	target := gatewayprotocol.BackupExportTarget{
		Target: gatewayprotocol.Target{
			Cluster:   strings.TrimSpace(req.URL.Query().Get("cluster")),
			Namespace: gs.Namespace,
			Name:      gs.Name,
			UID:       string(gs.UID),
		},
		Export:    exp.Name,
		ExportUID: string(exp.UID),
	}
	resp, err := h.gateway.BackupExportDownload(req.Context(), target, req.Header)
	if err != nil {
		return nil, backupUpstreamStatus(err), fmt.Errorf("backup archive worker is unreachable: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, http.StatusBadGateway, fmt.Errorf("backup archive worker returned %s", http.StatusText(resp.StatusCode))
	}
	return resp, http.StatusOK, nil
}

// stream copies the archive to the client. The status line and headers are
// sent before the first byte, so a failure after that point cannot become an
// error response. It records the failure and aborts the connection, so the
// client sees a failed download rather than a truncated file (FR-006).
func (h *backupArchiveHandler) stream(w http.ResponseWriter, req *http.Request, resp *http.Response, src *backupSource, format, auditPath, target string) {
	completion := src.completion
	if completion.IsZero() {
		completion = time.Now()
	}
	// The content type comes from the format, not from the worker's header.
	w.Header().Set("Content-Type", backupArchiveContentType(format))
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.%s"`,
		src.backup.Spec.ServerRef.Name, completion.UTC().Format("20060102-150405"), format))
	if src.backup.Status.Size != nil {
		w.Header().Set("X-Gameplane-Estimated-Bytes", strconv.FormatInt(src.backup.Status.Size.Value(), 10))
	}
	w.WriteHeader(http.StatusOK)

	dst := flushingWriter{ctx: req.Context(), w: w, rc: http.NewResponseController(w)}
	_, err := io.Copy(dst, resp.Body)
	if err == nil {
		// A worker can finish with a clean EOF as the stream grant is revoked.
		// The request must still be active to complete the HTTP response.
		err = req.Context().Err()
	}
	if err != nil {
		slog.Warn("backup archive stream interrupted", "path", auditPath, "err", err)
		h.correct(req, auditPath, target, "stream_failed", http.StatusBadGateway)
		// net/http aborts the response without a clean chunked terminator.
		// chi's Recoverer re-panics http.ErrAbortHandler, so the abort reaches the server.
		panic(http.ErrAbortHandler)
	}
}

// deleteExport removes the export once the request has ended. It runs on a
// context detached from the request so a client disconnect does not skip it.
func (h *backupArchiveHandler) deleteExport(ctx context.Context, k *kube.Client, ns, name, uid string) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backupArchiveDeleteTimeout)
	defer cancel()
	if err := k.DeleteBackupExport(cctx, ns, name, uid); err != nil {
		slog.Warn("backup download: delete export failed", "export", name, "err", err)
	}
}

// backupArchiveContentType maps a validated format to its media type.
func backupArchiveContentType(format string) string {
	if format == backupArchiveFormatZip {
		return "application/zip"
	}
	return "application/gzip"
}

// backupUpstreamStatus maps a transport failure to 504 for a timeout and 502 otherwise.
func backupUpstreamStatus(err error) int {
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

// flushingWriter flushes after every write so the client receives bytes as
// they are produced.
type flushingWriter struct {
	ctx context.Context
	w   http.ResponseWriter
	rc  *http.ResponseController
}

func (f flushingWriter) Write(p []byte) (int, error) {
	// The transport may already have buffered the next chunk at cancellation.
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := f.w.Write(p)
	if err == nil {
		// Flush is best effort: a writer without flush support still delivers the bytes.
		_ = f.rc.Flush()
	}
	return n, err
}
