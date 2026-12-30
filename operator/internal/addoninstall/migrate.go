package addoninstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/addon"
)

const (
	// MigrationSecret holds the old settings, and one key per add-on that
	// still has to be installed. The main chart writes it before an upgrade.
	MigrationSecret = "gameplane-addon-migration"
	// migrationValuesKey is the key with the old settings as JSON.
	migrationValuesKey = "values.json"

	// MigrationBudget ends the tries well before Helm's default timeout of
	// five minutes, because a hook that is cut off fails the main upgrade.
	MigrationBudget  = 3 * time.Minute
	migrationRetry   = 10 * time.Second
	migrationCleanup = 30 * time.Second
	// migrationForget is shorter: what it leaves behind has no effect, and
	// the rights must still go before Kubernetes kills a stopped Pod.
	migrationForget = 10 * time.Second

	// migrationAttempt starts the attempt of every revision a migration
	// makes, so that the installer of the panel never takes one for its own.
	migrationAttempt = "migration-"

	migrationRequester = "helm upgrade"
	migrationAgain     = "To try again with the old settings, run the same upgrade of the main chart once more."
)

// Migration installs the add-ons that replace the optional features an
// upgraded main release had on (spec 058, contracts/migration.md). It runs
// once, in a Job of the upgrade, and never fails it: what could not be
// installed is written down for the Add-ons section.
type Migration struct {
	Installer *Installer
	Old       OldValues
	// Pending are the add-ons to install.
	Pending []addon.Name
	// RoleBinding is the ClusterRoleBinding that gives this Job its rights.
	// The Job removes it itself, so the rights end with the work even when
	// the helm command that started it is gone.
	RoleBinding string
	// ServiceAccount is the account of this Job, and JobName and JobUID name
	// the Job. Kubernetes deletes the account together with the Job, so the
	// rights end even when neither helm nor this process gets to it.
	ServiceAccount string
	JobName        string
	JobUID         types.UID
	// Retry is the pause between two tries; zero means the default.
	Retry time.Duration
}

// LoadMigration reads the mounted MigrationSecret and checks that every
// add-on's settings can be made from it.
func LoadMigration(dir string) (OldValues, []addon.Name, error) {
	files := os.DirFS(dir)
	data, err := fs.ReadFile(files, migrationValuesKey)
	if err != nil {
		return OldValues{}, nil, fmt.Errorf("read the old settings: %w", err)
	}
	old, err := ParseOldValues(data)
	if err != nil {
		return OldValues{}, nil, err
	}
	var pending []addon.Name
	for _, n := range addon.Names() {
		switch _, err := fs.Stat(files, string(n)); {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return OldValues{}, nil, fmt.Errorf("read %s: %w", filepath.Join(dir, string(n)), err)
		}
		if _, err := old.For(n); err != nil {
			return OldValues{}, nil, err
		}
		pending = append(pending, n)
	}
	return old, pending, nil
}

// Run installs the add-ons side by side until they are done or ctx ends, and
// then gives its rights back.
func (m *Migration) Run(ctx context.Context) {
	m.Installer.migrating = true
	if err := m.tieAccount(ctx); err != nil {
		m.Installer.Logger.Warn("account of the migration not tied to its Job, this process removes its rights at the end", "err", err)
	}
	var work sync.WaitGroup
	for _, n := range m.Pending {
		work.Go(func() { m.move(ctx, n) })
	}
	work.Wait()

	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), migrationForget)
	defer cancel()
	if err := m.forget(cleanup); err != nil {
		m.Installer.Logger.Error("old settings not removed, they have no effect any more", "secret", MigrationSecret, "err", err)
	}
	if err := m.revoke(context.WithoutCancel(ctx)); err != nil {
		m.Installer.Logger.Error("rights of the migration not removed, they end with its Job", "clusterRoleBinding", m.RoleBinding, "err", err)
	}
}

// tieAccount makes the Job the owner of its account.
func (m *Migration) tieAccount(ctx context.Context) error {
	if m.ServiceAccount == "" || m.JobName == "" || m.JobUID == "" {
		return nil
	}
	patch, err := json.Marshal(map[string]any{"metadata": map[string]any{"ownerReferences": []metav1.OwnerReference{
		{APIVersion: "batch/v1", Kind: "Job", Name: m.JobName, UID: m.JobUID},
	}}})
	if err != nil {
		return fmt.Errorf("encode patch: %w", err)
	}
	callCtx, cancel := context.WithTimeout(ctx, migrationForget)
	defer cancel()
	accounts := m.Installer.Client.CoreV1().ServiceAccounts(m.Installer.Namespace)
	if _, err := accounts.Patch(callCtx, m.ServiceAccount, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("write ServiceAccount %s: %w", m.ServiceAccount, err)
	}
	return nil
}

// revoke removes the binding, with a time limit of its own: nothing that went
// wrong before may use up the time for it.
func (m *Migration) revoke(ctx context.Context) error {
	if m.RoleBinding == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, migrationCleanup)
	defer cancel()
	pause := time.Second
	if m.Retry != 0 {
		pause = m.Retry
	}
	for {
		err := m.Installer.Client.RbacV1().ClusterRoleBindings().Delete(ctx, m.RoleBinding, metav1.DeleteOptions{})
		if err == nil || apierrors.IsNotFound(err) {
			return nil
		}
		if !wait(ctx, pause) {
			return fmt.Errorf("delete ClusterRoleBinding %s: %w", m.RoleBinding, err)
		}
	}
}

func (m *Migration) move(ctx context.Context, n addon.Name) {
	i := m.Installer
	logger := i.Logger.With("addon", string(n), "version", i.Version)
	run := addon.Run{
		Action: addon.ActionInstall, Version: i.Version, State: addon.RunFailed,
		RequestedBy: migrationRequester, StartedAt: i.now(),
	}
	pause := m.Retry
	if pause == 0 {
		pause = migrationRetry
	}
	var reason error
	for {
		run.Attempts++
		err := m.install(ctx, n, fmt.Sprintf("%s%d-%d", migrationAttempt, run.StartedAt.Unix(), run.Attempts))
		if err == nil {
			logger.Info("add-on installed", "attempts", run.Attempts)
			reason = nil
			break
		}
		// A try that was cut off says less than the one before it.
		if reason == nil || ctx.Err() == nil {
			reason = err
		}
		logger.Warn("add-on not installed", "attempt", run.Attempts, "err", err)
		if !wait(ctx, pause) {
			break
		}
	}

	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), migrationCleanup)
	defer cancel()
	if reason == nil {
		if err := m.settle(finish, n); err != nil {
			logger.Error("finished move not written down, the next upgrade sees it", "err", err)
		}
		return
	}
	finished := i.now()
	run.FinishedAt = &finished
	run.Error = strings.TrimRight(reason.Error(), ".\n ") + ". " + migrationAgain
	if err := m.writeFailure(finish, n, &run); err != nil {
		logger.Error("failed move not written down", "err", err)
	}
}

func wait(ctx context.Context, pause time.Duration) bool {
	timer := time.NewTimer(pause)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// install makes the Helm release of one add-on, unless there is one already.
func (m *Migration) install(ctx context.Context, n addon.Name, attempt string) error {
	i := m.Installer
	values, err := m.Old.For(n)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	seen, latest, err := i.observe(callCtx, n)
	if err != nil {
		return err
	}
	// Someone was faster. Its settings are theirs.
	if seen.Settled || seen.Installed && seen.Manager != addon.ManagerHelm {
		return nil
	}
	if err := i.releaseLock(callCtx, latest); err != nil {
		return err
	}
	return i.Helm.Apply(ctx, n, addon.ActionInstall, attempt, values)
}

// settle removes the earlier failure of an add-on and then takes it off the
// list. In this order an interruption leaves it on the list, and the next
// upgrade settles it.
func (m *Migration) settle(ctx context.Context, n addon.Name) error {
	patch, err := json.Marshal(map[string]any{"data": map[string]any{string(n): nil}})
	if err != nil {
		return fmt.Errorf("encode patch: %w", err)
	}
	core := m.Installer.Client.CoreV1()
	if _, err := core.ConfigMaps(m.Installer.Namespace).Patch(ctx, addon.MigrationConfigMap, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("write ConfigMap %s: %w", addon.MigrationConfigMap, err)
	}
	if _, err := core.Secrets(m.Installer.Namespace).Patch(ctx, MigrationSecret, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("write Secret %s: %w", MigrationSecret, err)
	}
	return nil
}

// forget deletes the old settings once no add-on needs them any more.
func (m *Migration) forget(ctx context.Context) error {
	secrets := m.Installer.Client.CoreV1().Secrets(m.Installer.Namespace)
	secret, err := secrets.Get(ctx, MigrationSecret, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Secret %s: %w", MigrationSecret, err)
	}
	for _, n := range addon.Names() {
		if _, left := secret.Data[string(n)]; left {
			return nil
		}
	}
	unchanged := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{ResourceVersion: &secret.ResourceVersion}}
	if err := secrets.Delete(ctx, MigrationSecret, unchanged); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete Secret %s: %w", MigrationSecret, err)
	}
	return nil
}

func (m *Migration) writeFailure(ctx context.Context, n addon.Name, run *addon.Run) error {
	encoded, err := json.Marshal(run)
	if err != nil {
		return fmt.Errorf("encode the failure: %w", err)
	}
	data := map[string]string{string(n): string(encoded)}
	patch, err := json.Marshal(map[string]any{"data": data})
	if err != nil {
		return fmt.Errorf("encode patch: %w", err)
	}
	configMaps := m.Installer.Client.CoreV1().ConfigMaps(m.Installer.Namespace)
	// Two add-ons can fail at once: whoever comes second finds the ConfigMap.
	for range 2 {
		_, err = configMaps.Patch(ctx, addon.MigrationConfigMap, types.MergePatchType, patch, metav1.PatchOptions{})
		if !apierrors.IsNotFound(err) {
			break
		}
		_, err = configMaps.Create(ctx, &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Name: addon.MigrationConfigMap, Namespace: m.Installer.Namespace}, Data: data,
		}, metav1.CreateOptions{})
		if !apierrors.IsAlreadyExists(err) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("write ConfigMap %s: %w", addon.MigrationConfigMap, err)
	}
	return nil
}
