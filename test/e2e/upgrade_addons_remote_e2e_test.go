//go:build e2e

package e2e

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"
)

// remoteSplitAddons are the features that this test moves on one cluster. The
// telemetry receiver, which deploy/kind/e2e.sh installs as an add-on, stays.
func remoteSplitAddons(clusterID string, sftpArgs ...string) []addonCase {
	return []addonCase{
		{name: "dns", args: []string{"--set", dnsLayerValues(clusterID)}, workload: true},
		{name: "sftp", args: sftpArgs, workload: true},
	}
}

// TestMultiCluster_UpgradeSplit moves a central panel and then a remote
// cluster across the split into add-on charts, in the order of the upgrade
// guide (spec 058): each cluster has its own main release and its own add-ons,
// and moving one leaves the features of the other alone. Both have DNS and
// SFTP; on the remote cluster SFTP signs in to the central panel.
//
// It changes the main releases of both clusters, so it is not parallel. No login.
func TestMultiCluster_UpgradeSplit(t *testing.T) {
	envB, _ := ensureClusterB(t)
	central := newSplitPanel(t, addonsNamespace, "gameplane")
	remote := newSplitPanel(t, addonsNamespace, "gameplane")
	remote.env = envB

	// Only its name matters here: the endpoint starts without the central
	// panel, and TestMultiCluster_GatewayParity signs in through a real one.
	const token = "e2e-split-remote-token"
	if out, err := envB.Kubectl(t.Context(), "create", "secret", "generic", token, "--namespace", addonsNamespace,
		"--from-literal=token=gpsftps_e2e-split-remote"); err != nil {
		t.Fatalf("create the remote service token: %v\n%s", err, out)
	}
	type cluster struct {
		*splitPanel
		where string
		moved []addonCase
		now   []addonCase // what it runs, with the receiver, which is there throughout
		kept  map[string]map[string]keptObject
	}
	receiver := addonCase{name: "telemetry-receiver", workload: true}
	clusters := []*cluster{
		{splitPanel: central, where: "the central panel", moved: remoteSplitAddons("e2e-split-central")},
		{splitPanel: remote, where: "the remote cluster", moved: remoteSplitAddons("e2e-split-remote",
			"--set", "apiURL=https://central.e2e-split.invalid,serviceTokenSecret="+token)},
	}
	t.Cleanup(func() {
		// On CI, keep a failed move for the workflow's failure dump.
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		for _, c := range clusters {
			for _, a := range c.moved {
				if out, err := exec.CommandContext(ctx, "helm", "uninstall", a.release(), "--namespace", c.namespace,
					"--kube-context", c.env.Context, "--ignore-not-found", "--wait", "--timeout", "2m").CombinedOutput(); err != nil {
					t.Logf("uninstall %s on %s: %v\n%s", a.release(), c.where, err, out)
				}
			}
		}
		if out, err := envB.Kubectl(ctx, "delete", "secret/"+token, "--namespace", addonsNamespace, "--ignore-not-found"); err != nil {
			t.Logf("delete the remote service token: %v\n%s", err, out)
		}
	})

	for _, c := range clusters {
		c.now = append(inMainChart(c.moved), receiver)
		if out, err := c.helm("upgrade", c.release, c.chartWith(t, c.moved), "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("give %s the features before the split: %v\n%s", c.where, err, out)
		}
		c.requireAddons(t, "on "+c.where+" before the split", c.now)
		c.kept = c.handedOver(t)
		if _, ok := c.kept["gameplane-sftp"]["secret/gameplane-sftp-host-key"]; !ok {
			t.Fatalf("%s has no SFTP host key to move", c.where)
		}
		if _, ok := c.kept["gameplane-dns"]["configmap/gameplane-dns-identity"]; !ok {
			t.Fatalf("%s has no DNS identity to move", c.where)
		}
	}
	for i, c := range clusters {
		if out, err := c.helm("upgrade", c.release, c.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("upgrade %s: %v\n%s", c.where, err, out)
		}
		c.requireAddons(t, "on "+c.where+" after its upgrade", []addonCase{receiver})
		c.requireHandedOver(t, "on "+c.where+" after its upgrade", c.kept)
		// The other cluster has moved already, or still runs the old chart.
		other := clusters[1-i]
		other.requireAddons(t, "on "+other.where+" while "+c.where+" moves", other.now)
		for _, a := range c.moved {
			c.installAddon(t, a)
		}
		c.now = append(slices.Clone(c.moved), receiver)
		c.requireAddons(t, "on "+c.where+" with its add-ons", c.now)
		c.requireHandedOver(t, "on "+c.where+" with its add-ons", c.kept)
	}
}
