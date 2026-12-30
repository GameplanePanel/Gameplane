// Package addoninstall runs Helm for the add-ons the main admin installs or
// upgrades from the panel (spec 058, User Story 6). It is the only part with
// the rights an install needs, so it trusts nothing the API wrote: each
// request is checked again, and the charts come from the installer's own image.
package addoninstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/metadata"

	"github.com/GameplanePanel/gameplane/addon"
)

const (
	pollInterval    = 3 * time.Second
	observeInterval = 30 * time.Second
	callTimeout     = 20 * time.Second

	// expiresAfter is how long a request may wait for its start. An older one
	// is refused, so an installer that was away does not surprise the admin.
	expiresAfter = 15 * time.Minute
	// maxAttempts bounds how often a run that keeps being cut off is started.
	maxAttempts = 3
)

// Installer carries out the requests of one namespace.
type Installer struct {
	Client    kubernetes.Interface
	Metadata  metadata.Interface
	Helm      Helm
	Namespace string
	// Version is the version of the charts in the image.
	Version string
	Logger  *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	// migrating is set for the one run of an upgrade (migrate.go).
	migrating bool

	mu     sync.Mutex
	active map[addon.Name]bool
	runs   sync.WaitGroup
}

func (i *Installer) now() time.Time {
	if i.Now != nil {
		return i.Now().UTC()
	}
	return time.Now().UTC()
}

// CheckCharts makes sure the image holds all seven charts.
func CheckCharts(dir string) error {
	for _, n := range addon.Names() {
		if _, err := os.Stat(ChartFile(dir, n)); err != nil {
			return fmt.Errorf("chart of %s: %w", n, err)
		}
	}
	return nil
}

// Run works until ctx ends, then waits for Helm to stop. A run that is cut
// off this way stays "running" in the status and is taken up at the next start.
func (i *Installer) Run(ctx context.Context) {
	defer i.runs.Wait()
	poll := time.NewTicker(pollInterval)
	defer poll.Stop()
	observe := time.NewTicker(observeInterval)
	defer observe.Stop()
	i.report(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-observe.C:
			i.report(ctx)
		case <-poll.C:
			if err := i.poll(ctx); err != nil && ctx.Err() == nil {
				i.Logger.Error("add-on requests not read", "err", err)
			}
		}
	}
}

// poll starts every request that has not been carried out.
func (i *Installer) poll(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	requests, err := i.configMap(callCtx, addon.RequestConfigMap)
	if err != nil {
		return err
	}
	if len(requests.Data) == 0 {
		return nil
	}
	status, err := i.configMap(callCtx, addon.StatusConfigMap)
	if err != nil {
		return err
	}
	for _, n := range addon.Names() {
		if data := requests.Data[string(n)]; data != "" {
			i.take(ctx, n, data, status.Data[string(n)])
		}
	}
	return nil
}

func (i *Installer) configMap(ctx context.Context, name string) (*corev1.ConfigMap, error) {
	cm, err := i.Client.CoreV1().ConfigMaps(i.Namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read ConfigMap %s: %w", name, err)
	}
	return cm, nil
}

// take starts the request of one add-on unless it is running or done.
func (i *Installer) take(ctx context.Context, n addon.Name, data, lastRun string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.active[n] {
		return
	}
	req, values, requestErr := addon.DecodeRequest(n, data)
	if req.ID == "" {
		i.Logger.Warn("add-on request ignored", "addon", string(n), "err", requestErr)
		return
	}
	var last addon.Run
	if lastRun != "" {
		if err := json.Unmarshal([]byte(lastRun), &last); err != nil {
			i.Logger.Warn("status of the last add-on run is unreadable", "addon", string(n), "err", err)
			last = addon.Run{}
		}
	}
	if last.ID == req.ID && last.State != addon.RunRunning {
		return
	}

	run := addon.Run{
		ID: req.ID, Action: req.Action, Version: i.Version, State: addon.RunRunning,
		RequestedBy: req.RequestedBy, StartedAt: i.now(), Attempts: 1,
	}
	resumed := last.ID == req.ID
	if resumed {
		run.StartedAt = last.StartedAt
		run.Attempts = last.Attempts + 1
	}
	switch {
	case requestErr != nil:
	case !resumed && i.now().Sub(req.RequestedAt) > expiresAfter:
		requestErr = errors.New("the installer was not running when this was asked for; ask again")
	case run.Attempts > maxAttempts:
		requestErr = fmt.Errorf("the installer was stopped %d times during this run", maxAttempts)
	}

	if i.active == nil {
		i.active = map[addon.Name]bool{}
	}
	i.active[n] = true
	i.runs.Go(func() {
		defer func() {
			i.mu.Lock()
			delete(i.active, n)
			i.mu.Unlock()
		}()
		i.carryOut(ctx, n, run, values, resumed, requestErr)
	})
}

// carryOut runs one request and writes how it ended.
func (i *Installer) carryOut(ctx context.Context, n addon.Name, run addon.Run, values map[string]any, resumed bool, refusal error) {
	logger := i.Logger.With("addon", string(n), "action", string(run.Action), "version", run.Version, "run", run.ID, "requestedBy", run.RequestedBy)
	err := refusal
	if err == nil {
		// Without a written "running" a restart could not tell that the run
		// had begun, so nothing starts before it.
		if writeErr := i.writeRun(ctx, n, run); writeErr != nil {
			logger.Error("add-on run not started", "err", writeErr)
			return
		}
		logger.Info("add-on run started", "attempt", run.Attempts)
		err = i.apply(ctx, n, run, values, resumed)
	}
	if ctx.Err() != nil {
		logger.Info("add-on run interrupted, it goes on at the next start")
		return
	}
	finished := i.now()
	run.FinishedAt = &finished
	run.State = addon.RunSucceeded
	if err != nil {
		run.State = addon.RunFailed
		run.Error = err.Error()
		logger.Warn("add-on run failed", "err", err)
	} else {
		logger.Info("add-on run succeeded")
	}
	i.report(ctx)
	if err := i.writeRun(ctx, n, run); err != nil {
		// The status still says "running", so the next poll takes the
		// request up again; Helm then finds the work done.
		logger.Error("result of the add-on run not written", "err", err)
	}
}

func (i *Installer) apply(ctx context.Context, n addon.Name, run addon.Run, values map[string]any, resumed bool) error {
	checkCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	seen, latest, err := i.observe(checkCtx, n)
	if err != nil {
		return err
	}
	if err := i.allowed(run.Action, seen, resumed); err != nil {
		return err
	}
	if err := i.releaseLock(checkCtx, latest); err != nil {
		return err
	}
	return i.Helm.Apply(ctx, n, run.Action, fmt.Sprintf("%s-%d", run.ID, run.Attempts), values)
}

// allowed refuses what the panel must not do to an add-on as it is now.
func (i *Installer) allowed(action addon.Action, seen addon.Observed, resumed bool) error {
	if !seen.Installed {
		if action == addon.ActionUpgrade {
			return errors.New("the add-on is not installed")
		}
		return nil
	}
	switch seen.Manager {
	case addon.ManagerHelm:
	case addon.ManagerArgoCD:
		return errors.New("the add-on is managed by Argo CD; change it there")
	case addon.ManagerFlux:
		return errors.New("the add-on is managed by Flux; change it there")
	default:
		return errors.New("the add-on was not installed with Helm; change it with the tool that installed it")
	}
	if addon.State(seen.Version, i.Version) == addon.StateAhead {
		return fmt.Errorf("the add-on is at version %s, newer than the panel (%s)", seen.Version, i.Version)
	}
	// An install starts from the defaults, so it would drop the settings.
	if action == addon.ActionInstall && seen.Settled && !resumed {
		return errors.New("the add-on is already installed")
	}
	return nil
}

// report writes what the installer sees and that it is alive.
func (i *Installer) report(ctx context.Context) {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	status := addon.InstallerStatus{Version: i.Version, SeenAt: i.now(), Addons: map[addon.Name]addon.Observed{}}
	for _, n := range addon.Names() {
		seen, _, err := i.observe(callCtx, n)
		if err != nil {
			if ctx.Err() == nil {
				i.Logger.Error("add-ons not looked at", "err", err)
			}
			return
		}
		status.Addons[n] = seen
	}
	if err := i.writeStatus(callCtx, addon.KeyInstaller, status); err != nil && ctx.Err() == nil {
		i.Logger.Error("installer status not written", "err", err)
	}
}

func (i *Installer) writeRun(ctx context.Context, n addon.Name, run addon.Run) error {
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	return i.writeStatus(callCtx, string(n), run)
}

// writeStatus replaces one key of the status, so runs of two add-ons never
// overwrite each other.
func (i *Installer) writeStatus(ctx context.Context, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode status: %w", err)
	}
	patch, err := json.Marshal(map[string]any{"data": map[string]string{key: string(encoded)}})
	if err != nil {
		return fmt.Errorf("encode status patch: %w", err)
	}
	if _, err := i.Client.CoreV1().ConfigMaps(i.Namespace).Patch(ctx, addon.StatusConfigMap, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("write ConfigMap %s: %w", addon.StatusConfigMap, err)
	}
	return nil
}
