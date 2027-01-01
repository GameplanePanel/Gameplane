package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/workerconn"
)

// Both worker certificates cover the complete in-cluster Service name.
// Use it consistently with the local API, without relying on search domains.
func archiveWorkerURL(service, namespace, path, uid string) string {
	return "https://" + service + "." + namespace + ".svc.cluster.local:9443/" + path + "/" + uid
}

// Limit each dial independently of the stream. A dropped first connection
// must leave time for another attempt before the gateway deadline.
func (h *handler) archiveTransport() (*http.Transport, error) {
	transport, err := h.transport(h.cfg.AgentTLS)
	if err != nil {
		return nil, err
	}
	if dial := transport.DialContext; dial != nil {
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			attempt, cancel := context.WithTimeout(ctx, workerconn.DialTimeout)
			defer cancel()
			return dial(attempt, network, addr)
		}
	}
	return transport, nil
}

// Neither a worker response nor the incoming upload reader's error belongs
// in the log. Keep the diagnostic independent of the request and its body.
func logArchiveFailure(ctx context.Context, operation string, err error) {
	slog.WarnContext(ctx, "gateway archive worker request failed", "operation", operation, "cause", archiveFailureCause(err))
}

func archiveFailureCause(err error) string {
	var op *net.OpError
	var lookup *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.As(err, &lookup):
		return "dns"
	case errors.As(err, &cert):
		return "certificate"
	case errors.As(err, &op) && op.Op == "dial":
		return "connect"
	}
	return "transfer"
}

// serveBackupExport streams one ready backup archive from its export worker.
// Every identity in the route is re-checked on each request: the GameServer,
// the BackupExport's UID, and the Backup it names, which must belong to the
// same GameServer and carry the UID the export pinned.
func (h *handler) serveBackupExport(w http.ResponseWriter, req *http.Request, target gatewayprotocol.BackupExportTarget) {
	if req.URL.RawPath != "" || req.URL.RawQuery != "" || target.Cluster != h.cfg.Cluster || !h.namespaceAllowed(target.Namespace) || req.Method != http.MethodGet || !validUpgrade(req.Header, false) {
		http.NotFound(w, req)
		return
	}
	if req.ContentLength != 0 {
		http.Error(w, "backup export download has no request body", http.StatusBadRequest)
		return
	}
	ctx, cancel := h.requestContext(req.Context(), req.TLS.PeerCertificates[0].NotAfter, true)
	defer cancel()
	req = req.WithContext(ctx)
	lookupCtx, finishLookup := context.WithTimeout(ctx, operationTimeout)
	defer finishLookup()
	if err := h.verifyTarget(lookupCtx, target.Target); err != nil {
		http.NotFound(w, req)
		return
	}
	export, err := h.client.GetBackupExport(lookupCtx, target.Namespace, target.Export)
	if err != nil || export == nil || string(export.UID) != target.ExportUID || export.DeletionTimestamp != nil {
		http.NotFound(w, req)
		return
	}
	backup, err := h.client.GetBackup(lookupCtx, target.Namespace, export.Spec.BackupRef.Name)
	finishLookup()
	if err != nil || !backupExportBelongs(backup, export, target) {
		http.NotFound(w, req)
		return
	}
	// An empty phase means the operator has not reconciled the export yet.
	if export.Status.Phase == "" || export.Status.Phase == kube.BackupExportPhasePending {
		http.Error(w, "backup export is still preparing", http.StatusConflict)
		return
	}
	if export.Status.Phase != kube.BackupExportPhaseReady || len(validation.IsDNS1123Label(export.Status.ServiceName)) != 0 {
		http.NotFound(w, req)
		return
	}
	transport, err := h.archiveTransport()
	if err != nil {
		http.Error(w, "backup export credentials unavailable", http.StatusServiceUnavailable)
		return
	}
	defer transport.CloseIdleConnections()
	// restic can wait for the repository lock before the first byte. ctx
	// still ends the request on client disconnect or peer expiry.
	transport.ResponseHeaderTimeout = 0
	upstreamURL := archiveWorkerURL(export.Status.ServiceName, target.Namespace, "export", target.ExportUID)
	resp, err := workerconn.Do(ctx, transport.RoundTrip, func(rctx context.Context, _ io.Reader) (*http.Request, error) {
		return http.NewRequestWithContext(rctx, http.MethodGet, upstreamURL, nil)
	}, nil)
	if errors.Is(err, workerconn.ErrBuildRequest) {
		http.Error(w, "backup export unavailable", http.StatusBadGateway)
		return
	}
	if err != nil {
		logArchiveFailure(ctx, "export", err)
		http.Error(w, "backup export worker unavailable", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		http.Error(w, "unexpected backup export upgrade", http.StatusBadGateway)
		return
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		http.Error(w, "backup export redirects are not supported", http.StatusBadGateway)
		return
	}
	for _, name := range []string{"Content-Type", "Content-Disposition"} {
		if value := resp.Header.Get(name); value != "" {
			w.Header().Set(name, value)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if err := copyFlushing(w, resp.Body); err != nil {
		if errors.Is(err, errClientGone) {
			// The client left mid-stream; there is nobody to tell.
			return
		}
		// The status line is already on the wire, so the response cannot be
		// turned into an error. Abort the connection so the client sees an
		// unexpected EOF rather than a clean end of a truncated archive.
		panic(http.ErrAbortHandler)
	}
}

// backupExportBelongs reports whether the Backup named by the export is the
// one the export pinned and is owned by the GameServer the route names.
func backupExportBelongs(backup *kube.Backup, export *kube.BackupExport, target gatewayprotocol.BackupExportTarget) bool {
	return backup != nil && backup.DeletionTimestamp == nil && backup.UID != "" && string(backup.UID) == export.Spec.BackupUID &&
		backup.Name == export.Spec.BackupRef.Name && backup.Namespace == target.Namespace &&
		backup.Spec.ServerRef.Name == target.Name && backup.ServerUID != "" && backup.ServerUID == target.UID
}

// errClientGone reports that the client write or flush failed: the client
// has left, so the copy stops without aborting anything.
var errClientGone = errors.New("client went away")

// copyFlushing copies the worker's body to the client, flushing after every
// chunk so long archives reach the client as they are produced. It returns
// errClientGone when a client write or flush fails, and a non-nil error
// (other than errClientGone) when the worker's body fails before io.EOF.
func copyFlushing(w http.ResponseWriter, body io.Reader) error {
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				return errClientGone
			}
			if flushErr := rc.Flush(); flushErr != nil {
				return errClientGone
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return fmt.Errorf("read backup export from worker: %w", readErr)
		}
	}
}

// restoreUploadDefaultMaxBytes caps one upload body when the gateway has no
// configured limit (spec 041: 20 GiB).
const restoreUploadDefaultMaxBytes int64 = 20 << 30

// restoreUploadReplyLimit bounds how much of the receiver's reply is relayed.
const restoreUploadReplyLimit = 4 << 10

// serveRestoreUpload streams one uploaded archive to its receiver worker. Every
// identity in the route is re-checked on each request: the GameServer, the
// Restore's UID, and the Restore itself, which must target the same GameServer,
// carry an upload, and be Receiving with a receiver Service. The body is
// streamed with the length the client declared; a failure before the worker
// answers is reported as 502, and the worker sees a truncated body and aborts.
func (h *handler) serveRestoreUpload(w http.ResponseWriter, req *http.Request, target gatewayprotocol.RestoreUploadTarget) {
	if req.URL.RawPath != "" || req.URL.RawQuery != "" || target.Cluster != h.cfg.Cluster || !h.namespaceAllowed(target.Namespace) || req.Method != http.MethodPut || !validUpgrade(req.Header, false) {
		http.NotFound(w, req)
		return
	}
	if req.ContentLength <= 0 {
		http.Error(w, "restore upload requires a Content-Length", http.StatusLengthRequired)
		return
	}
	maxBytes := h.cfg.BackupsMaxUploadBytes
	if maxBytes == 0 {
		maxBytes = restoreUploadDefaultMaxBytes
	}
	if req.ContentLength > maxBytes {
		http.Error(w, "restore upload too large", http.StatusRequestEntityTooLarge)
		return
	}
	ctx, cancel := h.requestContext(req.Context(), req.TLS.PeerCertificates[0].NotAfter, true)
	defer cancel()
	req = req.WithContext(ctx)
	lookupCtx, finishLookup := context.WithTimeout(ctx, operationTimeout)
	defer finishLookup()
	if err := h.verifyTarget(lookupCtx, target.Target); err != nil {
		http.NotFound(w, req)
		return
	}
	restore, err := kube.GetRestore(lookupCtx, h.client.Dynamic, target.Namespace, target.Restore)
	finishLookup()
	if err != nil {
		http.Error(w, "restore lookup unavailable", http.StatusServiceUnavailable)
		return
	}
	if !restoreUploadBelongs(restore, target) {
		http.NotFound(w, req)
		return
	}
	if restore.Spec.Upload.DeclaredBytes != req.ContentLength {
		http.Error(w, "restore upload size changed", http.StatusConflict)
		return
	}
	if restore.Status.Phase != kube.RestorePhaseReceiving {
		http.Error(w, "restore is not receiving an upload", http.StatusConflict)
		return
	}
	receiver := ""
	if restore.Status.Upload != nil {
		receiver = restore.Status.Upload.ReceiverService
	}
	if receiver == "" {
		http.Error(w, "restore upload receiver is not ready", http.StatusConflict)
		return
	}
	if len(validation.IsDNS1123Label(receiver)) != 0 {
		http.NotFound(w, req)
		return
	}
	transport, err := h.archiveTransport()
	if err != nil {
		http.Error(w, "restore upload credentials unavailable", http.StatusServiceUnavailable)
		return
	}
	defer transport.CloseIdleConnections()
	upstreamURL := archiveWorkerURL(receiver, target.Namespace, "upload", target.RestoreUID)
	resp, err := workerconn.Do(ctx, transport.RoundTrip, func(rctx context.Context, b io.Reader) (*http.Request, error) {
		upstream, err := http.NewRequestWithContext(rctx, http.MethodPut, upstreamURL, b)
		if err != nil {
			return nil, fmt.Errorf("build restore upload request: %w", err)
		}
		upstream.ContentLength = req.ContentLength
		return upstream, nil
	}, req.Body)
	if errors.Is(err, workerconn.ErrBuildRequest) {
		http.Error(w, "restore upload unavailable", http.StatusBadGateway)
		return
	}
	if err != nil {
		logArchiveFailure(ctx, "upload", err)
		http.Error(w, "restore upload worker unavailable; the archive was not confirmed", http.StatusBadGateway)
		return
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		http.Error(w, "unexpected restore upload upgrade", http.StatusBadGateway)
		return
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		http.Error(w, "restore upload redirects are not supported", http.StatusBadGateway)
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(resp.Body, restoreUploadReplyLimit))
}

// restoreUploadBelongs reports whether the Restore is the one the route names:
// the same UID, not being deleted, an upload restore, and targeting the
// GameServer the route names.
func restoreUploadBelongs(restore *kube.Restore, target gatewayprotocol.RestoreUploadTarget) bool {
	return restore != nil && restore.DeletionTimestamp == nil && string(restore.UID) == target.RestoreUID &&
		restore.Name == target.Restore && restore.Namespace == target.Namespace && restore.Spec.Upload != nil && restore.Spec.BackupRef == nil &&
		restore.Spec.ServerRef.Name == target.Name && restore.ServerUID != "" && restore.ServerUID == target.UID
}
