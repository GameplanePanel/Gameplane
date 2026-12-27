package handlers

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/GameplanePanel/gameplane/addon"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
)

const (
	addonRunBodyLimit = 8 << 10
	// addonSettleTime is how long a finished run still counts as running while
	// the add-on's record has not reached this pod: the kubelet brings it
	// within about 90 seconds, and the feature is on from then.
	addonSettleTime = 3 * time.Minute
	// addonResultInterval is how often finished runs are looked for.
	addonResultInterval = 10 * time.Second
	// addonAuditTimeout bounds the row of a request that was not handed on,
	// which is written even when the caller has gone.
	addonAuditTimeout = 5 * time.Second
	maxAuditedReason  = 500
)

// AddonInstaller is the API's side of installing add-ons from the panel (spec
// 058, User Story 6). It holds no right to install anything: it writes the
// request ConfigMap and reads the status ConfigMap of the installer.
type AddonInstaller struct {
	Kube      kubernetes.Interface
	Namespace string
	Auditor   *audit.Auditor
	Store     *db.Store
	Logger    *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// addonInstallState tells the dashboard whether add-ons can be installed here.
type addonInstallState struct {
	// Available is false while the installer does not report.
	Available bool `json:"available"`
	// Allowed is true for the main admin only (FR-032).
	Allowed bool `json:"allowed"`
	// Version is the version an install or upgrade brings.
	Version string `json:"version,omitempty"`
	// Namespace is where the add-ons go: beside the panel.
	Namespace string `json:"namespace"`
}

type addonRunView struct {
	Action      addon.Action   `json:"action"`
	State       addon.RunState `json:"state"`
	RequestedBy string         `json:"requestedBy"`
	StartedAt   time.Time      `json:"startedAt"`
	Error       string         `json:"error,omitempty"`
}

// addonRuns is one look at the two ConfigMaps.
type addonRuns struct {
	installer addon.InstallerStatus
	fresh     bool
	requests  *corev1.ConfigMap
	runs      map[addon.Name]addon.Run
	now       time.Time
}

func (a *AddonInstaller) now() time.Time {
	if a.Now != nil {
		return a.Now().UTC()
	}
	return time.Now().UTC()
}

func (a *AddonInstaller) read(ctx context.Context) (*addonRuns, error) {
	configMaps := a.Kube.CoreV1().ConfigMaps(a.Namespace)
	requests, err := configMaps.Get(ctx, addon.RequestConfigMap, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read add-on requests: %w", err)
	}
	status, err := configMaps.Get(ctx, addon.StatusConfigMap, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read add-on installer status: %w", err)
	}
	seen := &addonRuns{requests: requests, runs: map[addon.Name]addon.Run{}, now: a.now()}
	if data := status.Data[addon.KeyInstaller]; data != "" {
		if err := json.Unmarshal([]byte(data), &seen.installer); err != nil {
			return nil, fmt.Errorf("decode add-on installer status: %w", err)
		}
	}
	seen.fresh = seen.now.Sub(seen.installer.SeenAt) < addon.InstallerFresh
	for _, n := range addon.Names() {
		if data := status.Data[string(n)]; data != "" {
			var run addon.Run
			if err := json.Unmarshal([]byte(data), &run); err != nil {
				return nil, fmt.Errorf("decode the last run of %s: %w", n, err)
			}
			seen.runs[n] = run
		}
	}
	return seen, nil
}

// pending is the request of an add-on the installer has not answered yet.
func (s *addonRuns) pending(n addon.Name) *addon.RunRequest {
	data := s.requests.Data[string(n)]
	if data == "" {
		return nil
	}
	var req addon.RunRequest
	if json.Unmarshal([]byte(data), &req) != nil || req.ID == "" || req.ID == s.runs[n].ID {
		return nil
	}
	return &req
}

// view is what the dashboard shows of the last run, nil when nothing.
func (s *addonRuns) view(status addon.Status) *addonRunView {
	n := status.Name
	if req := s.pending(n); req != nil {
		return &addonRunView{Action: req.Action, State: addon.RunRunning, RequestedBy: req.RequestedBy, StartedAt: req.RequestedAt}
	}
	run, ok := s.runs[n]
	if !ok {
		return nil
	}
	view := &addonRunView{Action: run.Action, State: run.State, RequestedBy: run.RequestedBy, StartedAt: run.StartedAt}
	seen := s.installer.Addons[n]
	switch run.State {
	case addon.RunRunning:
		return view
	case addon.RunSucceeded:
		here := status.Installed && status.Record.Version == run.Version
		if here || run.FinishedAt == nil || s.now.Sub(*run.FinishedAt) > addonSettleTime {
			return nil
		}
		view.State = addon.RunRunning
		return view
	default:
		// Put right since, for example with the command. The time still tells
		// that after an upgrade of the panel, when the versions differ again.
		if seen.Installed && seen.Deployed && (addon.State(seen.Version, s.installer.Version) == addon.StateOK ||
			run.FinishedAt != nil && seen.DeployedAt != nil && seen.DeployedAt.After(*run.FinishedAt)) {
			return nil
		}
		view.State = addon.RunFailed
		view.Error = run.Error
		return view
	}
}

// action is what can be started for an add-on now, empty for nothing.
func (s *addonRuns) action(status addon.Status) addon.Action {
	if !s.fresh {
		return ""
	}
	view := s.view(status)
	if view != nil && view.State == addon.RunRunning {
		return ""
	}
	seen := s.installer.Addons[status.Name]
	if !seen.Installed {
		// The mounted record goes later than the add-on itself.
		if status.Installed {
			return ""
		}
		return addon.ActionInstall
	}
	if seen.Manager != addon.ManagerHelm {
		return ""
	}
	state := addon.State(seen.Version, s.installer.Version)
	switch {
	case state == addon.StateAhead || state == addon.StateUnreadable:
		return ""
	case seen.RecordMissing:
		// Brings the record back and keeps the settings.
		return addon.ActionUpgrade
	case !seen.Deployed && !seen.Settled && view != nil && view.State == addon.RunFailed:
		return view.Action
	case state == addon.StateBehind || !seen.Deployed:
		return addon.ActionUpgrade
	default:
		return ""
	}
}

// fill adds the install state to the list of add-ons.
func (s *addonRuns) fill(entry *addonEntry, status addon.Status, allowed bool, upgradeCommand string) {
	entry.Run = s.view(status)
	if seen := s.installer.Addons[status.Name]; s.fresh && seen.RecordMissing && !status.Installed {
		// Another install would reset its settings.
		entry.Installed, entry.Version, entry.State = true, seen.Version, string(addon.StateUnreadable)
		entry.InstallCommand, entry.UpgradeCommand = "", upgradeCommand
	}
	if manager := s.installer.Addons[status.Name].Manager; manager != addon.ManagerHelm {
		entry.Manager = manager
	}
	if allowed {
		entry.Action = s.action(status)
	}
}

// mountAddonRuns lets the main admin install and upgrade add-ons with POST
// /admin/addons/{name}/runs (contracts/panel-install.md). It is mounted only when
// the main chart runs the installer.
func mountAddonRuns(r chi.Router, source AddonSource, installer *AddonInstaller) {
	r.Post("/admin/addons/{name}/runs", func(w http.ResponseWriter, req *http.Request) {
		user := auth.UserFromContext(req.Context())
		if !user.IsPrimaryAdmin() {
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("only the main admin can install or upgrade add-ons"))
			return
		}
		n := addon.Name(chi.URLParam(req, "name"))
		if !slices.Contains(addon.Names(), n) {
			httperr.WriteCode(w, req, http.StatusNotFound, errors.New("no such add-on"))
			return
		}
		var body struct {
			Action   addon.Action   `json:"action"`
			Settings addon.Settings `json:"settings"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, req.Body, addonRunBodyLimit))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&body); err != nil {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid request body"))
			return
		}
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			httperr.WriteCode(w, req, http.StatusBadRequest, errors.New("invalid request body"))
			return
		}
		code, err := installer.ask(req.Context(), source, n, body.Action, body.Settings, user.Username, req.URL.Path)
		if err != nil {
			httperr.WriteCode(w, req, code, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
}

// ask checks a request and hands it to the installer, which checks it again.
func (a *AddonInstaller) ask(ctx context.Context, source AddonSource, n addon.Name, action addon.Action, settings addon.Settings, username, path string) (int, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("make a run id: %w", err)
	}
	request := addon.RunRequest{ID: hex.EncodeToString(id), Action: action, Settings: settings, RequestedBy: username, RequestedAt: a.now()}
	encoded, err := json.Marshal(request)
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("encode the request: %w", err)
	}
	// The installer's own check, so what it would refuse never gets there.
	_, values, err := addon.DecodeRequest(n, string(encoded))
	if err != nil {
		var setting *addon.SettingError
		if errors.As(err, &setting) {
			return http.StatusBadRequest, setting
		}
		return http.StatusBadRequest, err
	}
	// The address must also be one the SFTP pages can show.
	if address, ok := values["publicAddress"].(string); ok && n == addon.SFTP && !validSFTPAddress(address) {
		return http.StatusBadRequest, &addon.SettingError{Setting: addon.SettingPublicAddress, Reason: "must be a host or host:port"}
	}

	seen, err := a.read(ctx)
	if err != nil {
		return http.StatusInternalServerError, err
	}
	if !seen.fresh {
		return http.StatusServiceUnavailable, errors.New("the add-on installer is not running")
	}
	status := addon.Status{Name: n}
	for _, s := range source.Snapshot() {
		if s.Name == n {
			status = s
		}
	}
	if allowed := seen.action(status); allowed != action {
		if view := seen.view(status); view != nil && view.State == addon.RunRunning {
			return http.StatusConflict, errors.New("an install or upgrade of this add-on is already running")
		}
		return http.StatusConflict, fmt.Errorf("the add-on cannot be changed with %q now; reload the list", action)
	}

	// The installer keeps one result per add-on, and this request replaces it.
	if last, ok := seen.runs[n]; ok && last.State != addon.RunRunning {
		if err := a.recordResult(ctx, n, last); err != nil {
			return http.StatusInternalServerError, fmt.Errorf("record the last run: %w", err)
		}
	}
	// The audit row comes first: without it nothing is asked for (FR-033).
	reason := fmt.Sprintf("%s %s %s asked for, run %s", action, addon.ChartName(n), seen.installer.Version, request.ID)
	if err := a.Auditor.WriteSync(ctx, http.MethodPost, path, string(n), reason, http.StatusAccepted); err != nil {
		return http.StatusInternalServerError, err
	}
	requests := seen.requests.DeepCopy()
	if requests.Data == nil {
		requests.Data = map[string]string{}
	}
	requests.Data[string(n)] = string(encoded)
	// The version read above makes this fail when someone else asked since.
	if _, err := a.Kube.CoreV1().ConfigMaps(a.Namespace).Update(ctx, requests, metav1.UpdateOptions{}); err != nil {
		// The row above says it was asked for, so a second one says that it
		// was not handed on.
		code, outcome := http.StatusInternalServerError, "not confirmed"
		failure := fmt.Errorf("write the add-on request: %w", err)
		if apierrors.IsConflict(err) {
			code, outcome = http.StatusConflict, "not started"
			failure = errors.New("another add-on change was asked for at the same time; try again")
		}
		reason = fmt.Sprintf("%s %s %s %s, run %s", action, addon.ChartName(n), seen.installer.Version, outcome, request.ID)
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), addonAuditTimeout)
		defer cancel()
		if auditErr := a.Auditor.WriteSync(writeCtx, http.MethodPost, path, string(n), reason, code); auditErr != nil {
			a.Logger.Error("refused add-on run not recorded", "run", request.ID, "err", auditErr)
			return code, failure
		}
		audit.MarkRecorded(ctx)
		return code, failure
	}
	audit.MarkRecorded(ctx)
	return http.StatusAccepted, nil
}

// RunResults writes the result of each finished run to the audit log until
// ctx ends. Run it on the leading replica.
func (a *AddonInstaller) RunResults(ctx context.Context) {
	ticker := time.NewTicker(addonResultInterval)
	defer ticker.Stop()
	recorded := map[string]bool{}
	for {
		if err := a.recordResults(ctx, recorded); err != nil && ctx.Err() == nil {
			a.Logger.Error("results of add-on runs not recorded", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (a *AddonInstaller) recordResults(ctx context.Context, recorded map[string]bool) error {
	seen, err := a.read(ctx)
	if err != nil {
		return err
	}
	for _, n := range addon.Names() {
		run, ok := seen.runs[n]
		if !ok || run.State == addon.RunRunning || recorded[run.ID] {
			continue
		}
		if err := a.recordResult(ctx, n, run); err != nil {
			return fmt.Errorf("record the last run of %s: %w", n, err)
		}
		recorded[run.ID] = true
	}
	return nil
}

func (a *AddonInstaller) recordResult(ctx context.Context, n addon.Name, run addon.Run) error {
	tx, err := a.Store.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.ExecContext(ctx, `INSERT INTO addon_run_results(run_id, recorded_at) VALUES (?, ?) ON CONFLICT(run_id) DO NOTHING`, run.ID, a.now().Unix())
	if err != nil {
		return fmt.Errorf("claim the run: %w", err)
	}
	if added, err := result.RowsAffected(); err != nil || added == 0 {
		return err
	}
	status, reason := http.StatusOK, fmt.Sprintf("%s %s %s succeeded, run %s", run.Action, addon.ChartName(n), run.Version, run.ID)
	if run.State == addon.RunFailed {
		status = http.StatusInternalServerError
		reason = fmt.Sprintf("%s %s %s failed, run %s: %s", run.Action, addon.ChartName(n), run.Version, run.ID, run.Error)
	}
	if len(reason) > maxAuditedReason {
		reason = strings.ToValidUTF8(reason[:maxAuditedReason], "")
	}
	return a.Auditor.CommitReceipt(ctx, tx, audit.Event{
		Actor: run.RequestedBy, Method: http.MethodPost, Path: "/admin/addons/" + string(n) + "/runs/" + run.ID,
		Target: string(n), Status: status, Reason: reason,
	}, audit.Attribution{})
}
