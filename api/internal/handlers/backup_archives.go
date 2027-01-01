package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/gatewayprotocol"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/api/internal/ws"
	"github.com/GameplanePanel/gameplane/pki"
)

// Backup archive downloads (spec 041). A download creates a BackupExport,
// waits for the operator to start the export worker, streams the archive
// from it, and deletes the export when the request ends.
const (
	backupArchiveFormatTarGz = "tar.gz"
	backupArchiveFormatZip   = "zip"

	// backupArchiveAgentPort is the port the export worker Service listens on.
	backupArchiveAgentPort = 9443
	// backupArchiveDefaultMaxExports is used when the configured cap is unset.
	backupArchiveDefaultMaxExports = 3

	backupArchivePollInterval      = time.Second
	backupArchiveStartTimeout      = 120 * time.Second
	backupArchiveDeleteTimeout     = 10 * time.Second
	backupArchiveCorrectionTimeout = 5 * time.Second
)

// BackupArchiveConfig holds the cluster-wide settings for backup archive
// downloads.
type BackupArchiveConfig struct {
	// GatewayNamespace is the central namespace holding enrolled gateway
	// credentials. Remote clusters are reached through it.
	GatewayNamespace string
	// MaxConcurrentExports caps active BackupExports per namespace (Helm
	// backups.maxConcurrentExports). Values below 1 select the default.
	MaxConcurrentExports int
	// AgentCABundle, AgentClientCert and AgentClientKey authenticate the
	// API to export workers in the local cluster over mTLS.
	AgentCABundle   string
	AgentClientCert string
	AgentClientKey  string
	// Caller holds the API's own certificate and replaces the three paths.
	Caller *pki.ServerCaller
	// MaxUploadBytes caps one archive upload (Helm backups.maxUploadSize).
	// Values below 1 select the default.
	MaxUploadBytes int64
}

// backupExportGateway is the cluster gateway call for remote archive streams.
type backupExportGateway interface {
	BackupExportDownload(ctx context.Context, target gatewayprotocol.BackupExportTarget, headers http.Header) (*http.Response, error)
}

// restoreUploadGateway is the cluster gateway call that streams an uploaded
// archive to a remote cluster's receiver.
type restoreUploadGateway interface {
	RestoreUploadStream(ctx context.Context, cluster string, target gatewayprotocol.RestoreUploadTarget, body io.Reader, contentLength int64) (*http.Response, error)
}

// backupExportHost is an in-cluster "host:port" authority that can only be
// produced by newBackupExportHost, so the export worker address is always
// built from validated DNS-1123 labels.
type backupExportHost string

// newBackupExportHost builds the export worker's in-cluster Service name
// (<service>.<ns>.svc.cluster.local:9443), or reports ok=false when either
// part is not a DNS-1123 label.
func newBackupExportHost(service, ns string) (backupExportHost, bool) {
	if !isDNS1123Label(service) || !isDNS1123Label(ns) {
		return "", false
	}
	return backupExportHost(fmt.Sprintf("%s.%s.svc.cluster.local:%d", service, ns, backupArchiveAgentPort)), true
}

// backupArchiveHandler serves GET /backups/{name}:download.
type backupArchiveHandler struct {
	reg       *kube.Registry
	auditor   *audit.Auditor
	cfg       BackupArchiveConfig
	tlsClient *http.Client
	gateway   backupExportGateway
	// uploads streams archive uploads to remote clusters (spec 041).
	uploads restoreUploadGateway
	// exportURL builds the worker URL for an export. Tests replace it to
	// point at a stand-in server.
	exportURL func(host backupExportHost, uid string) *url.URL
	// uploadURL builds the receiver URL for an upload. Tests replace it.
	uploadURL    func(host backupExportHost, uid string) *url.URL
	pollInterval time.Duration
	startTimeout time.Duration
	// exportSlots holds one single-slot channel per cluster and namespace
	// (see reserveExport).
	exportSlots sync.Map
}

// MountBackupArchives registers separate download, staging and confirmation
// operations. The streaming routes retain the original RBAC binding through
// worker startup. Confirmation checks the reviewed upload independently.
func MountBackupArchives(r chi.Router, reg *kube.Registry, auditor *audit.Auditor, cfg BackupArchiveConfig) {
	h := newBackupArchiveHandler(reg, auditor, cfg)
	r.Get("/backups/{name}:download", h.download)
	r.Post("/restores:upload", h.upload)
	r.Post("/restores/{name}:confirm", h.confirm)
}

func newBackupArchiveHandler(reg *kube.Registry, auditor *audit.Auditor, cfg BackupArchiveConfig) *backupArchiveHandler {
	if cfg.MaxConcurrentExports < 1 {
		cfg.MaxConcurrentExports = backupArchiveDefaultMaxExports
	}
	h := &backupArchiveHandler{
		reg:          reg,
		auditor:      auditor,
		cfg:          cfg,
		exportURL:    defaultBackupExportURL,
		uploadURL:    defaultRestoreUploadURL,
		pollInterval: backupArchivePollInterval,
		startTimeout: backupArchiveStartTimeout,
	}
	if cfg.Caller != nil {
		h.tlsClient = callerHTTPClient(cfg.Caller)
	} else if cfg.AgentCABundle != "" && cfg.AgentClientCert != "" && cfg.AgentClientKey != "" {
		h.tlsClient = buildAgentHTTPClient(cfg.AgentCABundle, cfg.AgentClientCert, cfg.AgentClientKey)
	}
	if cfg.GatewayNamespace != "" {
		gw := ws.NewCaptureGatewayClient(reg, cfg.GatewayNamespace)
		h.gateway = gw
		h.uploads = gw
	}
	return h
}

func defaultBackupExportURL(host backupExportHost, uid string) *url.URL {
	return &url.URL{Scheme: "https", Host: string(host), Path: "/export/" + uid}
}

// backupSource is the part of a Backup the download needs.
type backupSource struct {
	backup     *kube.Backup
	completion time.Time
	ready      bool
}

// download handles GET /backups/{name}:download?format=tar.gz|zip.
func (h *backupArchiveHandler) download(w http.ResponseWriter, req *http.Request) {
	k, ok := resolveAccessCluster(w, req, h.reg)
	if !ok {
		return
	}
	name := chi.URLParam(req, "name")
	ns, ok := resolveNS(w, req)
	if !ok {
		return
	}
	format := req.URL.Query().Get("format")
	if format == "" {
		format = backupArchiveFormatTarGz
	}
	auditPath := fmt.Sprintf("/backups/%s:download", name)
	target := fmt.Sprintf("%s:%s", name, format)
	selected, _, ok := recoverySelection(req, true)
	if !ok || len(req.URL.Query()["format"]) > 1 {
		h.refuseCode(w, req, auditPath, target, "bad_request", http.StatusBadRequest, errors.New("invalid archive selection"))
		return
	}

	if format != backupArchiveFormatTarGz && format != backupArchiveFormatZip {
		h.refuseCode(w, req, auditPath, target, "invalid_format", http.StatusBadRequest, errors.New("format must be tar.gz or zip"))
		return
	}

	src, err := loadBackupSource(req.Context(), k, ns, name)
	if err != nil {
		h.refuseCode(w, req, auditPath, target, "error", http.StatusInternalServerError, err)
		return
	}
	if src == nil || selected != "" && selected != string(src.backup.UID) || src.backup.DeletionTimestamp != nil || !grantArchive(req, k, "backups", name, string(src.backup.UID), "backups.download") {
		h.refuseCode(w, req, auditPath, target, "not_found", http.StatusNotFound, errors.New("not found"))
		return
	}
	if src.backup.Status.Phase != backupPhaseSucceeded || (src.backup.Spec.Strategy != "volume-snapshot" && !src.ready) {
		h.refuseMessage(w, req, auditPath, target, "not_ready", messages.New("server.backup.download.not_ready", nil))
		return
	}
	if src.backup.Spec.Strategy == "volume-snapshot" {
		h.refuseMessage(w, req, auditPath, target, "snapshot_strategy", messages.New("server.backup.download.snapshot_strategy", nil))
		return
	}

	// resolveCluster already validated the requested cluster, so RequestedCluster
	// names the cluster the export is made for.
	cluster := scope.RequestedCluster(req)
	release, err := h.reserveExport(req.Context(), cluster, ns)
	if err != nil {
		// The client went away while another download was being admitted.
		h.correct(req, auditPath, target, "client_disconnected", 499)
		return
	}
	defer release()
	active, err := k.CountActiveBackupExports(req.Context(), ns)
	if err != nil {
		h.refuseCode(w, req, auditPath, target, "error", http.StatusInternalServerError, err)
		return
	}
	if active >= h.cfg.MaxConcurrentExports {
		h.refuseMessage(w, req, auditPath, target, "busy", messages.New("server.backup.download.busy", nil))
		return
	}

	// The intent row is written before the export exists. A later failure
	// appends a correction row with the real outcome.
	if !h.auditOrFail(w, req, auditPath, target, "", http.StatusOK) {
		return
	}
	if !ws.StreamAuthorized(req.Context()) {
		h.archiveRevoked(w, req, auditPath, target)
		return
	}

	export, err := k.CreateBackupExport(req.Context(), ns, name, string(src.backup.UID), format, cluster, nil)
	// The next download may count now: this export exists or was never made.
	release()
	if err != nil {
		h.correct(req, auditPath, target, "create_failed", http.StatusInternalServerError)
		httperr.Write(w, req, err)
		return
	}
	defer h.deleteExport(req.Context(), k, ns, export.Name, string(export.UID))

	ready, reason, msg, err := h.awaitExport(req.Context(), k, ns, export)
	if err != nil {
		h.correct(req, auditPath, target, "error", http.StatusInternalServerError)
		httperr.Write(w, req, err)
		return
	}
	if ready == nil {
		if msg == nil {
			// The client went away while the export was starting.
			h.correct(req, auditPath, target, "client_disconnected", 499)
			return
		}
		h.correct(req, auditPath, target, reason, msg.Status)
		httperr.WriteMessage(w, req, msg)
		return
	}

	if !ws.StreamAuthorized(req.Context()) {
		h.archiveRevoked(w, req, auditPath, target)
		return
	}
	resp, status, err := h.openArchive(req, k, ns, src, ready)
	if err != nil {
		h.correct(req, auditPath, target, "open_failed", status)
		httperr.WriteCode(w, req, status, err)
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if !ws.StreamAuthorized(req.Context()) || !grantArchive(req, k, "backups", name, string(src.backup.UID), "backups.download") {
		h.archiveRevoked(w, req, auditPath, target)
		return
	}
	h.stream(w, req, resp, src, format, auditPath, target)
}

func (h *backupArchiveHandler) archiveRevoked(w http.ResponseWriter, req *http.Request, auditPath, target string) {
	if req.Context().Err() != nil {
		h.correct(req, auditPath, target, "client_disconnected", uploadClientClosedStatus)
		return
	}
	h.correct(req, auditPath, target, "access_changed", http.StatusNotFound)
	http.NotFound(w, req)
}

// reserveExport waits for the turn to count and create an export in a cluster's
// namespace. Without it, parallel downloads all count the same exports before
// any of them creates one, and the limit never applies. The returned function
// ends the turn and may be called more than once. It fails only when ctx ends
// first.
func (h *backupArchiveHandler) reserveExport(ctx context.Context, cluster, ns string) (func(), error) {
	v, _ := h.exportSlots.LoadOrStore(cluster+"/"+ns, make(chan struct{}, 1))
	slot, ok := v.(chan struct{})
	if !ok {
		return nil, fmt.Errorf("export slot of %s/%s has type %T", cluster, ns, v)
	}
	select {
	case slot <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("wait to create a backup export: %w", ctx.Err())
	}
	return sync.OnceFunc(func() { <-slot }), nil
}

// loadBackupSource fetches the Backup and the status fields the API needs.
// It returns nil, nil when the Backup does not exist. The typed kube.Backup
// does not carry completionTime, so the unstructured object is read as well.
func loadBackupSource(ctx context.Context, k *kube.Client, ns, name string) (*backupSource, error) {
	u, err := k.Dynamic.Resource(kube.GVRBackup).Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get backup %s: %w", name, err)
	}
	if u == nil || u.GetName() != name || u.GetNamespace() != ns || u.GetUID() == "" {
		return nil, nil
	}
	bk := &kube.Backup{}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, bk); err != nil {
		return nil, fmt.Errorf("get backup %s: convert from unstructured: %w", name, err)
	}
	bk.ServerUID = kube.ChildServerUID("backups", u)
	src := &backupSource{backup: bk, ready: resticBackupReady(u)}
	if s, found, _ := unstructured.NestedString(u.Object, "status", "completionTime"); found {
		if t, perr := time.Parse(time.RFC3339, s); perr == nil {
			src.completion = t
		}
	}
	return src, nil
}

// refuseCode records a refused request and writes a status with a plain error.
func (h *backupArchiveHandler) refuseCode(w http.ResponseWriter, req *http.Request, auditPath, target, reason string, status int, err error) {
	if !h.auditOrFail(w, req, auditPath, target, reason, status) {
		return
	}
	httperr.WriteCode(w, req, status, err)
}

// refuseMessage records a refused request and writes a registry message.
func (h *backupArchiveHandler) refuseMessage(w http.ResponseWriter, req *http.Request, auditPath, target, reason string, m *httperr.Message) {
	if !h.auditOrFail(w, req, auditPath, target, reason, m.Status) {
		return
	}
	httperr.WriteMessage(w, req, m)
}

// auditOrFail writes an audit row carrying the request's method (GET for
// downloads, POST for uploads and confirms). A failed write is not survivable:
// it writes a generic 500 and reports false, and the caller must return.
func (h *backupArchiveHandler) auditOrFail(w http.ResponseWriter, req *http.Request, auditPath, target, reason string, status int) bool {
	if err := h.auditor.WriteSync(req.Context(), req.Method, auditPath, target, reason, status); err != nil {
		httperr.WriteCode(w, req, http.StatusInternalServerError, errors.New("audit write failed"))
		return false
	}
	audit.MarkRecorded(req.Context())
	return true
}

// correct appends the real outcome after the intent row. It runs on a
// context detached from the request, so a disconnect cannot drop it.
func (h *backupArchiveHandler) correct(req *http.Request, auditPath, target, reason string, status int) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), backupArchiveCorrectionTimeout)
	defer cancel()
	if err := h.auditor.WriteSync(ctx, req.Method, auditPath, target, reason, status); err != nil {
		slog.Error("backup download: audit correction failed", "path", auditPath, "target", target, "reason", reason, "err", err)
	}
}
