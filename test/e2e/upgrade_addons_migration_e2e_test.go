//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The automatic move of the optional features to their add-on charts during
// `helm upgrade` (spec 058, contracts/migration.md).
const (
	splitUpgradeCluster = "gameplane-upgrade-split"

	migrationName = "gameplane-addon-migration"

	migrationNamespace = "e2e-addons-migration"
	migrationRelease   = "e2e-migration"
)

// allOldSettings turns on every optional feature of the main chart from
// before the split, as a user's values file did.
const allOldSettings = `
serviceMonitors: { enabled: true, scrapeNamespaceSelector: { matchLabels: { kubernetes.io/metadata.name: e2e-split-prometheus } } }
prometheusRules: { enabled: true }
grafanaDashboards: { enabled: true }
capture: { enabled: true, nodeDiagnostics: { enabled: true } }
dns: { enabled: true, clusterID: e2e-split, managers: { zone: { enabled: true, serviceType: NodePort }, rfc2136: { enabled: true } } }
sftp: { enabled: true }
mcpServer: { enabled: true }
api:
  audit: { webhook: { syslogBridge: { enabled: true, syslog: { addr: "e2e-split-syslog.invalid:514" } } } }
  telemetry: { receiver: { enabled: true } }
`

// requireNoMigrationRights checks that nothing is left of the account the move
// ran with, whatever its result.
func (p *splitPanel) requireNoMigrationRights(t *testing.T) {
	t.Helper()
	for _, object := range []string{"clusterrole", "clusterrolebinding"} {
		name := fmt.Sprintf("%s/%s-%s-addon-migration", object, p.release, p.namespace)
		if out, err := p.env.Kubectl(t.Context(), "get", name, "--ignore-not-found", "-o", "name"); err != nil || strings.TrimSpace(out) != "" {
			t.Fatalf("%s after the upgrade = %q (%v), want it gone", name, out, err)
		}
	}
	if _, err := p.env.K8s.CoreV1().ServiceAccounts(p.namespace).Get(t.Context(), migrationName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("get the ServiceAccount of the move: %v, want it gone", err)
	}
}

// requireMoveDone checks that no old setting is kept for another try.
func (p *splitPanel) requireMoveDone(t *testing.T) {
	t.Helper()
	if _, err := p.env.K8s.CoreV1().Secrets(p.namespace).Get(t.Context(), migrationName, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("get the Secret with the old settings: %v, want it gone", err)
	}
	if failed := p.failedMoves(t); len(failed) != 0 {
		t.Fatalf("failed moves = %v, want none", failed)
	}
}

// failedMoves is what the upgrade wrote down for the Add-ons section.
func (p *splitPanel) failedMoves(t *testing.T) map[string]string {
	t.Helper()
	record, err := p.env.K8s.CoreV1().ConfigMaps(p.namespace).Get(t.Context(), migrationName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("get the failed moves: %v", err)
	}
	return record.Data
}

// migrationLog is the log of the move's Job, for a failure message. It names
// add-ons, versions and Helm's errors, never the old settings.
func (p *splitPanel) migrationLog(t *testing.T) string {
	t.Helper()
	out, err := p.env.Kubectl(t.Context(), "logs", "job/"+migrationName, "--namespace", p.namespace, "--tail=50")
	if err != nil {
		return fmt.Sprintf("no log: %v", err)
	}
	return out
}

// TestUpgrade_SplitCharts upgrades the PUBLISHED previous release, with every
// optional feature on, to the working tree (spec 058 User Story 1): one
// `helm upgrade` with unchanged values moves all seven to their add-on charts.
//
//   - every object of the hand-over list is still the same object, with what
//     was stored in the receiver's volume and the diagnostics namespace;
//   - each add-on is a deployed Helm release that runs and owns its objects;
//   - the near-admin rights of the move are gone;
//   - the panel lists all seven;
//   - the same upgrade once more, old settings included, changes nothing.
//
// It needs the cluster of deploy/kind/upgrade.sh with
// GAMEPLANE_UPGRADE_ADDONS=1, and changes its release. One admin login.
func TestUpgrade_SplitCharts(t *testing.T) {
	if envInstance.ClusterName != splitUpgradeCluster {
		t.Skip("requires the dedicated " + splitUpgradeCluster + " kind cluster")
	}
	ctx := t.Context()
	ensureMonitoringAddon(t)
	p := newSplitPanel(t, addonsNamespace, "gameplane")
	from := upgradeFromVersion()

	values := filepath.Join(t.TempDir(), "old-values.yaml")
	if err := os.WriteFile(values, []byte(allOldSettings), 0o600); err != nil {
		t.Fatalf("write the old values: %v", err)
	}
	if out, err := p.helm("upgrade", p.release, "oci://ghcr.io/gameplanepanel/charts/gameplane", "--version", from,
		"--reuse-values", "--values", values, "--wait", "--timeout", "10m"); err != nil {
		t.Fatalf("turn every optional feature on in %s: %v\n%s", from, err, out)
	}
	api, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the API Deployment: %v", err)
	}
	if image := api.Spec.Template.Spec.Containers[0].Image; !strings.HasPrefix(image, "ghcr.io/") {
		t.Fatalf("the install runs %s, not a published release", image)
	}
	// Data of the two features that store some in the cluster.
	onReceiverVolume(t, "e2e-split-data-write", `printf %s "$1" > /data/e2e-marker`)
	diagnostics := envInstance.K8s.CoreV1().ConfigMaps("gameplane-diagnostics")
	if _, err := diagnostics.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "e2e-split-marker"},
		Data: map[string]string{"marker": movedMarker}}, metav1.CreateOptions{}); err != nil {
		t.Fatalf("store data in the diagnostics namespace: %v", err)
	}
	requireData := func(when, pod string) {
		t.Helper()
		onReceiverVolume(t, pod, `test "$(cat /data/e2e-marker)" = "$1"`)
		if marker, err := diagnostics.Get(t.Context(), "e2e-split-marker", metav1.GetOptions{}); err != nil || marker.Data["marker"] != movedMarker {
			t.Fatalf("data in the diagnostics namespace %s: %v, %v", when, marker, err)
		}
	}
	kept := p.handedOver(t)
	for _, name := range []string{"telemetry-receiver", "dns", "sftp", "audit-syslog-bridge", "node-diagnostics"} {
		if len(kept["gameplane-"+name]) == 0 {
			t.Fatalf("the install has no data of %s to move", name)
		}
	}

	upgrade := func(when string) {
		t.Helper()
		started := time.Now()
		if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values",
			"--set", "image.registry=gameplane-test,image.tag="+p.tag+",operator.agentImage=gameplane-test/agent:"+p.tag,
			"--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("%s: %v\n%s\nlog of the move:\n%s", when, err, out, p.migrationLog(t))
		}
		t.Logf("%s took %s", when, time.Since(started).Round(time.Second))
	}
	upgrade("upgrade across the split")
	p.requireNoMigrationRights(t)
	if failed := p.failedMoves(t); len(failed) != 0 {
		t.Fatalf("failed moves = %v, want none\nlog of the move:\n%s", failed, p.migrationLog(t))
	}
	p.requireMoveDone(t)

	addons := allAddons("")
	p.requireAddons(t, "after the upgrade", addons)
	p.requireHandedOver(t, "after the upgrade", kept)
	requireData("after the upgrade", "e2e-split-data-moved")
	history := func(release string) string {
		t.Helper()
		out, err := p.helm("history", release, "-o", "json")
		if err != nil {
			t.Fatalf("helm history %s: %v\n%s", release, err, out)
		}
		return strings.TrimSpace(out)
	}
	releases := map[string]string{}
	for _, a := range addons {
		releases[a.release()] = history(a.release())
	}
	for release, objects := range p.handedOver(t) {
		for name, object := range objects {
			if owner := object.Metadata.Annotations["meta.helm.sh/release-name"]; owner != release {
				t.Fatalf("%s is owned by %q after the upgrade, want %s", name, owner, release)
			}
		}
	}

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	cli := envInstance.APIClient(t, adminUsername, adminPassword)
	defer cli.Close()
	envInstance.Eventually(t, addonSeen, func() (bool, string) {
		list := listPanelAddons(ctx, t, cli)
		for _, a := range addons {
			if got := list.get(t, a.name); !got.Installed || got.Run != nil {
				return false, fmt.Sprintf("add-on %s = %+v, want it installed without a failed run", a.name, got)
			}
		}
		return true, ""
	})

	upgrade("same upgrade once more")
	p.requireNoMigrationRights(t)
	p.requireMoveDone(t)
	p.requireAddons(t, "after a second upgrade", addons)
	p.requireHandedOver(t, "after a second upgrade", kept)
	requireData("after a second upgrade", "e2e-split-data-again")
	for release, want := range releases {
		if got := history(release); got != want {
			t.Fatalf("history of %s = %s after a second upgrade, want %s", release, got, want)
		}
	}
}

// TestAddon_UpgradeSplit_PartFails upgrades a panel across the split while the
// telemetry receiver's add-on cannot be installed, because someone else owns a
// Service with its name:
//
//   - the upgrade itself succeeds, the panel runs, the volume is kept, and the
//     rights of the move are gone;
//   - the Add-ons section says why the receiver is missing;
//   - with the Service gone, the same upgrade installs the add-on over the
//     same volume and the message disappears.
//
// The panel has its own namespace, so its two logins do not count for the
// bucket's panel. The first upgrade takes over three minutes: the move keeps
// trying for that long.
func TestAddon_UpgradeSplit_PartFails(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	p := newSplitPanel(t, migrationNamespace, migrationRelease)
	legacy := p.legacyChart(legacyReceiverTemplate)
	// An install from before the split has no install record.
	if err := os.Remove(filepath.Join(legacy, "templates", "install-record.yaml")); err != nil {
		t.Fatalf("remove the install record: %v", err)
	}
	p.install(legacy)
	before := p.volume()

	services := envInstance.K8s.CoreV1().Services(p.namespace)
	foreign := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: receiverRelease},
		Spec:       corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
	}
	if _, err := services.Create(ctx, foreign, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the Service in the way: %v", err)
	}
	upgrade := func(when string) {
		t.Helper()
		if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--set", "api.telemetry.receiver.enabled=true",
			"--wait", "--timeout", "7m"); err != nil {
			t.Fatalf("%s: %v\n%s\nlog of the move:\n%s", when, err, out, p.migrationLog(t))
		}
	}
	requireSameVolume := func(when string) {
		t.Helper()
		if got := p.volume(); got.UID != before.UID || got.Spec.VolumeName != before.Spec.VolumeName || got.DeletionTimestamp != nil {
			t.Fatalf("volume = uid %s on %s %s, want uid %s on %s", got.UID, got.Spec.VolumeName, when, before.UID, before.Spec.VolumeName)
		}
	}

	upgrade("upgrade with a part that cannot be installed")
	p.requireNoMigrationRights(t)
	p.requireAPIAvailable()
	requireSameVolume("after the failed move")
	failed := p.failedMoves(t)
	var run struct {
		State string `json:"state"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(failed["telemetry-receiver"]), &run); err != nil || len(failed) != 1 {
		t.Fatalf("failed moves = %v (%v), want the telemetry receiver alone\nlog of the move:\n%s", failed, err, p.migrationLog(t))
	}
	if run.State != "failed" || !strings.Contains(run.Error, receiverRelease) {
		t.Fatalf("failed move = %+v, want an error that names %s", run, receiverRelease)
	}
	if records := p.addonRecords(t); slices.Contains(records, "telemetry-receiver") {
		t.Fatalf("presence records = %v after the failed move, want none of the receiver", records)
	}

	panel := &standalonePanel{t: t, password: "e2e-migration-pass-1"}
	if out, err := envInstance.KubectlWithStdin(ctx, panel.password+"\n", "exec", "-i", "-n", p.namespace, "deploy/gameplane-api", "-c", "api", "--",
		"/api", "bootstrap-admin", "--username=admin", "--password-stdin", "--force"); err != nil {
		t.Fatalf("bootstrap the panel's admin: %v: %s", err, out)
	}
	cli := panel.loginIn(p.namespace)
	envInstance.Eventually(t, addonSeen, func() (bool, string) {
		got := listPanelAddons(ctx, t, cli).get(t, "telemetry-receiver")
		return !got.Installed && got.Run != nil && got.Run.State == "failed" && strings.Contains(got.Run.Error, receiverRelease),
			fmt.Sprintf("receiver = %+v, want a failed install with its reason", got)
	})

	if err := services.Delete(ctx, receiverRelease, metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete the Service in the way: %v", err)
	}
	upgrade("same upgrade with the way free")
	p.requireNoMigrationRights(t)
	p.requireMoveDone(t)
	requireSameVolume("after the move")
	if owner := p.volume().Annotations["meta.helm.sh/release-name"]; owner != receiverRelease {
		t.Fatalf("the volume is owned by %q after the move, want %s", owner, receiverRelease)
	}
	envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
		d, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(ctx, receiverRelease, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return d.Status.AvailableReplicas >= 1, fmt.Sprintf("receiver Deployment status = %+v, want it available", d.Status)
	})
	cli = panel.loginIn(p.namespace) // the upgrade may have replaced the Pod behind the first connection
	envInstance.Eventually(t, addonSeen, func() (bool, string) {
		got := listPanelAddons(ctx, t, cli).get(t, "telemetry-receiver")
		return got.Installed && got.Run == nil, fmt.Sprintf("receiver = %+v, want it installed without a failed run", got)
	})
}
