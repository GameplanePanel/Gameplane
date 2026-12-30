//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	// firstPublicRelease is the first release published to GHCR (June 2026).
	// It never changes.
	firstPublicRelease = "0.2.0-beta.3"
	// lastReleaseBeforeAccessReset is the stop on the way. The per-server
	// access reset needs the role binding clusters and hashed audit events that
	// v0.2.0-beta.7 added, so an older database must first run a release that
	// migrates it without the reset. This is the newest one.
	lastReleaseBeforeAccessReset = "0.6.5"
)

// TestUpgrade_FromFirstRelease takes a populated install of the first public
// release to the working tree, the way docs/upgrades/per-server-access.md
// tells its owner to: first to v0.6.5, then through the fenced access reset.
// The server, its volume, the accounts, the panel database, the agent CA and
// the CRDs must be the same ones at every stop.
//
// deploy/kind/upgrade.sh installs the published chart and images. Not
// parallel: it upgrades the only release of its own cluster.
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
	)

	// ---- 1. fill the first release ---------------------------------------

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
		after := readUpgradeIdentity(ctx, t, "gameplane-agent-ca")
		for name, want := range before {
			if after[name] != want {
				t.Errorf("upgrade to %s changed %s: before %s, after %s", version, name, want, after[name])
			}
		}
		return client
	}

	// ---- 2. the last release before the access reset ---------------------

	settings := []string{
		"--kube-context", envInstance.Context, "--namespace", panelNamespace,
		"--set", "ingress.enabled=false", "--set", "web.enabled=false",
		// The seeded busybox server runs as root, as on the first release.
		"--set", "podSecurity.enforceRestricted=false",
		"--set", "api.resources.limits.memory=1Gi",
		"--set", "operator.leaderElect=false",
		"--set", "defaultModuleSource.enabled=false",
		"--wait", "--timeout", "6m",
	}
	stop := append([]string{"upgrade", "gameplane", upgradeFromChartRefFor(lastReleaseBeforeAccessReset),
		"--version", lastReleaseBeforeAccessReset}, settings...)
	if out, err := exec.CommandContext(ctx, "helm", stop...).CombinedOutput(); err != nil {
		t.Fatalf("upgrade %s to %s: %v\n%s", firstPublicRelease, lastReleaseBeforeAccessReset, err, out)
	}
	verify(lastReleaseBeforeAccessReset).Close()

	// ---- 3. the working tree ---------------------------------------------

	chart, err := findRepoRel("charts/gameplane")
	if err != nil {
		t.Fatal(err)
	}
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	latest := append([]string{"upgrade", "gameplane", filepath.Clean(chart),
		"--set", "image.registry=gameplane-test", "--set", "image.tag=" + tag,
		"--set", "operator.agentImage=gameplane-test/agent:" + tag}, settings...)
	migrationDryRun(ctx, t, latest, "unfenced upgrade of a first-release install", "api.accessMaintenance=true")
	checkpoint := rehearseUpgradeAccessReset(t, latest, "gameplane-test/api:"+tag, adminUser, adminPass, gs)
	latest = append(latest, "--set-string", "api.accessResetCheckpoint="+checkpoint)
	if out, err := exec.CommandContext(ctx, "helm", latest...).CombinedOutput(); err != nil {
		t.Fatalf("upgrade %s to the working tree: %v\n%s", lastReleaseBeforeAccessReset, err, out)
	}
	client := verify("the working tree")
	defer client.Close()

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
		current = current || c.Image == "gameplane-test/agent:"+tag
	}
	if !current {
		t.Errorf("the server does not run the working tree's agent: %+v", pod.Spec.Containers)
	}
}
