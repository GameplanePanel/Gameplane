//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The way from the first public release to the working tree that
// docs/upgrades asks for. None of these advances with a new release.
const (
	// firstPublicRelease is the first release published to GHCR (June 2026).
	firstPublicRelease = "0.2.0-beta.3"
	// lastReleaseBeforeAccessReset is the first stop. The per-server access
	// reset needs the role binding clusters and hashed audit events that
	// v0.2.0-beta.7 added, so an older database must first run a release that
	// migrates it without the reset.
	lastReleaseBeforeAccessReset = "0.6.5"
	// lastReleaseBeforeSplit is the second stop: the access reset happens
	// there, before the optional features move to their add-on charts.
	lastReleaseBeforeSplit = "0.7.0"
)

// TestUpgrade_FromFirstRelease takes a populated install of the first public
// release to the working tree: v0.6.5, v0.7.0 with the fenced access reset,
// then a plain upgrade that moves the one optional feature the first release
// had, the Grafana dashboards, to its add-on chart. The server, its volume,
// the accounts, the panel database, the agent CA and the CRDs must be the same
// ones at every stop.
//
// It needs the cluster of deploy/kind/upgrade.sh with
// GAMEPLANE_UPGRADE_ADDONS=1. Not parallel: it upgrades its only release.
func TestUpgrade_FromFirstRelease(t *testing.T) {
	if from := upgradeFromVersion(); from != firstPublicRelease {
		t.Fatalf("GAMEPLANE_UPGRADE_FROM is %s, this test starts from %s", from, firstPublicRelease)
	}
	ctx := t.Context()
	const (
		ns        = "gameplane-games"
		tmpl      = "e2e-first-release-busybox"
		gs        = "e2e-first-release"
		adminUser = "firstadmin"
		adminPass = "first-release-admin-pw-1"
		marker    = "gameplane-first-release-marker"
		dashboard = "gameplane-operator-dashboard"
	)

	p := newSplitPanel(t, panelNamespace, "gameplane")
	settings := []string{
		"--set", "ingress.enabled=false", "--set", "web.enabled=false",
		// The seeded busybox server runs as root, as on the first release.
		"--set", "podSecurity.enforceRestricted=false",
		"--set", "api.resources.limits.memory=1Gi",
		"--set", "operator.leaderElect=false",
		"--set", "defaultModuleSource.enabled=false",
		"--set", "grafanaDashboards.enabled=true",
		"--wait", "--timeout", "6m",
	}
	published := func(version string) []string {
		return append([]string{"upgrade", p.release, upgradeFromChartRefFor(version), "--version", version}, settings...)
	}
	// dashboardOwner is the Helm release that owns the dashboards.
	dashboardOwner := func() string {
		t.Helper()
		found, err := envInstance.K8s.CoreV1().ConfigMaps(p.namespace).Get(ctx, dashboard, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get the Grafana dashboard: %v", err)
		}
		return found.Annotations["meta.helm.sh/release-name"]
	}

	// ---- 1. fill the first release ---------------------------------------

	if out, err := p.helm(published(firstPublicRelease)...); err != nil {
		t.Fatalf("turn the dashboards on in %s: %v\n%s", firstPublicRelease, err, out)
	}
	if owner := dashboardOwner(); owner != p.release {
		t.Fatalf("the dashboards belong to %q on %s, want %s", owner, firstPublicRelease, p.release)
	}
	envInstance.BootstrapAdmin(t, adminUser, adminPass)
	admin := envInstance.APIClient(t, adminUser, adminPass)
	member, memberPass, _ := envInstance.CreateUser(t, admin, "operator", "e2e-first-release")
	admin.Close()

	applyBusyboxTemplate(t, tmpl)
	applyBusyboxGameServer(t, ns, gs, tmpl)
	waitPVCBound(t, ns, gs+"-data", 90*time.Second)
	pod := waitGameContainerReady(t, ns, gs+"-0", 2*time.Minute)
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0",
		"sh", "-c", "echo -n "+marker+" > /data/marker.txt && sync"); err != nil {
		t.Fatalf("write marker: %v\n%s", err, out)
	}
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(ns).Get(ctx, gs+"-data", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	before := readUpgradeIdentity(ctx, t, "gameplane-agent-ca")

	// verify checks everything the owner had on the first release. The server
	// must have left the pod it ran in at the stop before.
	verify := func(version string) *APIClient {
		t.Helper()
		client := verifyPopulatedUpgrade(t, ns, gs, marker, adminUser, adminPass, claim.UID, pod)
		pod = waitGameContainerReady(t, ns, gs+"-0", time.Minute)
		postgresAuditChecked(t, client) // reads the API, so it covers SQLite too
		waitAgentReachable(t, client, gs)
		user := envInstance.APIClient(t, member, memberPass)
		defer user.Close()
		var me struct{ Role string }
		if err := json.Unmarshal(assertAPIStatus(t, user, "/users/me", http.StatusOK), &me); err != nil {
			t.Fatal(err)
		}
		if me.Role != "operator" {
			t.Errorf("role of %s on %s = %q, want operator", member, version, me.Role)
		}
		after := readUpgradeIdentity(t.Context(), t, "gameplane-agent-ca")
		for name, want := range before {
			if after[name] != want {
				t.Errorf("upgrade to %s changed %s: before %s, after %s", version, name, want, after[name])
			}
		}
		return client
	}

	// ---- 2. the last release before the access reset ---------------------

	if out, err := p.helm(published(lastReleaseBeforeAccessReset)...); err != nil {
		t.Fatalf("upgrade %s to %s: %v\n%s", firstPublicRelease, lastReleaseBeforeAccessReset, err, out)
	}
	verify(lastReleaseBeforeAccessReset).Close()

	// ---- 3. the access reset, on the last release before the split -------

	reset := append(published(lastReleaseBeforeSplit), "--namespace", p.namespace, "--kube-context", envInstance.Context)
	migrationDryRun(ctx, t, reset, "unfenced upgrade of a first-release install", "api.accessMaintenance=true")
	image := "ghcr.io/gameplanepanel/gameplane/api:" + lastReleaseBeforeSplit
	if out, err := exec.CommandContext(ctx, "docker", "pull", "--quiet", image).CombinedOutput(); err != nil {
		t.Fatalf("pull %s for the access reset: %v\n%s", image, err, out)
	}
	checkpoint := rehearseUpgradeAccessReset(t, reset, image, adminUser, adminPass, gs)
	if out, err := p.helm(append(published(lastReleaseBeforeSplit), "--set-string", "api.accessResetCheckpoint="+checkpoint)...); err != nil {
		t.Fatalf("upgrade %s to %s: %v\n%s", lastReleaseBeforeAccessReset, lastReleaseBeforeSplit, err, out)
	}
	verify(lastReleaseBeforeSplit).Close()

	// ---- 4. the working tree, with the settings of the first release -----

	latest := append([]string{"upgrade", p.release, p.chart,
		"--set", "image.registry=gameplane-test,image.tag=" + p.tag + ",operator.agentImage=gameplane-test/agent:" + p.tag}, settings...)
	if out, err := p.helm(latest...); err != nil {
		t.Fatalf("upgrade %s to the working tree: %v\n%s\nlog of the move:\n%s", lastReleaseBeforeSplit, err, out, p.migrationLog(t))
	}
	client := verify("the working tree")
	defer client.Close()

	p.requireNoMigrationRights(t)
	p.requireMoveDone(t)
	if owner := dashboardOwner(); owner != monitoringRelease {
		t.Errorf("the dashboards belong to %q after the upgrade, want %s", owner, monitoringRelease)
	}
	for crd, file := range map[string]string{
		"gameservers.gameplane.local":   "gameplane.local_gameservers.yaml",
		"gametemplates.gameplane.local": "gameplane.local_gametemplates.yaml",
	} {
		if live, want := liveCRDStamp(ctx, t, crd), manifestCRDStamp(t, file); live != want {
			t.Errorf("CRD %s carries schema %q after the upgrade, want %q", crd, live, want)
		}
	}
	current := false
	for _, c := range pod.Spec.Containers {
		current = current || c.Image == "gameplane-test/agent:"+p.tag
	}
	if !current {
		t.Errorf("the server does not run the working tree's agent: %+v", pod.Spec.Containers)
	}
}
