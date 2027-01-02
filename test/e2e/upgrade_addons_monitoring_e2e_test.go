//go:build e2e

package e2e

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// legacyMonitoringTemplate is what the main chart rendered for a standalone
// panel with monitoring on before the split, reduced to names and labels.
const legacyMonitoringTemplate = `apiVersion: monitoring.coreos.com/v1
kind: ServiceMonitor
metadata:
  name: gameplane-api
  namespace: {{ .Release.Namespace }}
  labels: {{- include "gameplane.labels" . | nindent 4 }}
spec:
  selector:
    matchLabels: { app.kubernetes.io/name: gameplane-api }
  endpoints:
    - { port: metrics }
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: gameplane-api-dashboard
  namespace: {{ .Release.Namespace }}
  labels:
    {{- include "gameplane.labels" . | nindent 4 }}
    grafana_dashboard: "1"
data:
  gameplane-api.json: "{}"
`

// monitoringCRD stands in for one Prometheus Operator CRD: these tests check
// which objects the chart creates, and no Prometheus reads them.
const monitoringCRD = `---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: %[1]ss.monitoring.coreos.com
spec:
  group: monitoring.coreos.com
  scope: Namespaced
  names: { kind: %[2]s, plural: %[1]ss, singular: %[1]s }
  versions:
    - name: v1
      served: true
      storage: true
      schema:
        openAPIV3Schema: { type: object, x-kubernetes-preserve-unknown-fields: true }
`

var (
	monitoringOnce    sync.Once
	errMonitoringOnce error
)

// ensureMonitoringAddon installs the stand-in CRDs and builds the add-on
// chart, once for the tests that install it. The CRDs stay: the addons bucket
// owns its cluster.
func ensureMonitoringAddon(t *testing.T) {
	t.Helper()
	monitoringOnce.Do(func() {
		var crds strings.Builder
		var names []string
		for _, kind := range []string{"ServiceMonitor", "PodMonitor", "PrometheusRule"} {
			fmt.Fprintf(&crds, monitoringCRD, strings.ToLower(kind), kind)
			names = append(names, "crd/"+strings.ToLower(kind)+"s.monitoring.coreos.com")
		}
		file := filepath.Join(t.TempDir(), "monitoring-crds.yaml")
		if errMonitoringOnce = os.WriteFile(file, []byte(crds.String()), 0o600); errMonitoringOnce != nil {
			return
		}
		ctx := t.Context()
		if out, err := envInstance.Kubectl(ctx, "apply", "-f", file); err != nil {
			errMonitoringOnce = fmt.Errorf("apply the monitoring CRDs: %w: %s", err, out)
			return
		}
		if out, err := envInstance.Kubectl(ctx, append([]string{"wait", "--for=condition=Established", "--timeout=60s"}, names...)...); err != nil {
			errMonitoringOnce = fmt.Errorf("wait for the monitoring CRDs: %w: %s", err, out)
			return
		}
		if out, err := addonHelm(ctx, "dependency", "build", addonChartDir(monitoringRelease)); err != nil {
			errMonitoringOnce = fmt.Errorf("helm dependency build: %w: %s", err, out)
		}
	})
	if errMonitoringOnce != nil {
		t.Fatal(errMonitoringOnce)
	}
}

// monitoringObjects lists the monitors, rules and dashboards of a namespace
// as sorted kind/name entries.
func monitoringObjects(t *testing.T, namespace string) []string {
	t.Helper()
	out, err := envInstance.Kubectl(t.Context(), "get", "servicemonitors,podmonitors,prometheusrules", "--namespace", namespace, "-o", "name")
	if err != nil {
		t.Fatalf("list the monitors and rules: %v\n%s", err, out)
	}
	found := strings.Fields(out)
	out, err = envInstance.Kubectl(t.Context(), "get", "configmaps", "--namespace", namespace, "--selector", "grafana_dashboard=1", "-o", "name")
	if err != nil {
		t.Fatalf("list the dashboards: %v\n%s", err, out)
	}
	found = append(found, strings.Fields(out)...)
	found = slices.DeleteFunc(found, func(name string) bool { return !strings.Contains(name, "/") })
	slices.Sort(found)
	return found
}

// TestAddon_UpgradeSplit_Monitoring upgrades a panel that had monitoring on
// across the split (spec 058): one refusal names all three old settings, the
// upgrade then moves nothing because monitoring stores nothing, and the add-on
// brings the same monitor and dashboard back under the same names.
func TestAddon_UpgradeSplit_Monitoring(t *testing.T) {
	t.Parallel()
	ensureMonitoringAddon(t)
	p := newSplitPanel(t, splitMonitoringNamespace, splitMonitoringRelease)
	p.install(p.legacyChart(legacyMonitoringTemplate))
	before := monitoringObjects(t, p.namespace)
	if len(before) != 2 {
		t.Fatalf("monitoring objects before the split = %v, want the API monitor and dashboard", before)
	}
	revision := p.revision()

	out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values",
		"--set", "serviceMonitors.enabled=true,prometheusRules.enabled=true,grafanaDashboards.enabled=true")
	if err == nil {
		t.Fatalf("the upgrade with the old settings on succeeded\n%s", out)
	}
	for _, want := range []string{
		"serviceMonitors.enabled=true", "prometheusRules.enabled=true", "grafanaDashboards.enabled=true",
		"helm install gameplane-monitoring oci://ghcr.io/gameplanepanel/charts/gameplane-monitoring",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("refusal lacks %q:\n%s", want, out)
		}
	}
	if got := p.revision(); got != revision {
		t.Fatalf("release history = %s after the refusal, want %s", got, revision)
	}
	if got := monitoringObjects(t, p.namespace); !slices.Equal(got, before) {
		t.Fatalf("monitoring objects = %v after the refusal, want %v", got, before)
	}

	if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade to the chart after the split: %v\n%s", err, out)
	}
	if p.handsOver() {
		t.Fatal("the upgrade had a hand-over step, want none: monitoring stores nothing")
	}
	if got := monitoringObjects(t, p.namespace); len(got) != 0 {
		t.Fatalf("monitoring objects = %v between the upgrade and the add-on, want none", got)
	}
	if out, err := p.helm("install", monitoringRelease, addonChartDir(monitoringRelease), "--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("install the monitoring add-on: %v\n%s", err, out)
	}
	if got := monitoringObjects(t, p.namespace); !slices.Equal(got, before) {
		t.Fatalf("monitoring objects = %v with the add-on, want the ones from before the split %v", got, before)
	}
	p.requireAPIAvailable()
}

// TestAddon_Monitoring_InstallRemove installs the monitoring add-on beside the
// bucket's own panel, which runs the operator: every monitor, rule and
// dashboard is there under its documented name, the network of the games opens
// only once Prometheus is named, and an uninstall takes all of it away.
func TestAddon_Monitoring_InstallRemove(t *testing.T) {
	t.Parallel()
	ensureMonitoringAddon(t)
	ctx := t.Context()
	chart := addonChartDir(monitoringRelease)
	selector := `serviceMonitors.scrapeNamespaceSelector={"matchLabels":{"kubernetes.io/metadata.name":"e2e-addons-prometheus"}}`
	remove := func(t *testing.T) {
		t.Helper()
		if out, err := addonHelm(ctx, "uninstall", monitoringRelease, "--namespace", addonsNamespace, "--ignore-not-found", "--wait"); err != nil {
			t.Fatalf("helm uninstall %s: %v\n%s", monitoringRelease, err, out)
		}
	}

	if kubectlField(ctx, t, "configmap/gameplane-install", "{.data.networkPolicies}") == "true" {
		out, err := addonHelm(ctx, "install", monitoringRelease, chart, "--namespace", addonsNamespace)
		if err == nil || !strings.Contains(out, "requires serviceMonitors.scrapeNamespaceSelector") {
			t.Fatalf("install without naming Prometheus: err %v, want the refusal that names the setting\n%s", err, out)
		}
	}
	if out, err := addonHelm(ctx, "install", monitoringRelease, chart, "--namespace", addonsNamespace,
		"--set-json", selector, "--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("install the monitoring add-on: %v\n%s", err, out)
	}
	want := []string{
		"configmap/gameplane-api-dashboard",
		"configmap/gameplane-fleet-dashboards",
		"configmap/gameplane-operator-dashboard",
		"podmonitor.monitoring.coreos.com/gameplane-agent",
		"podmonitor.monitoring.coreos.com/gameplane-tunnel",
		"prometheusrule.monitoring.coreos.com/gameplane-certificates",
		"prometheusrule.monitoring.coreos.com/gameplane-operator",
		"prometheusrule.monitoring.coreos.com/gameplane-platform",
		"prometheusrule.monitoring.coreos.com/gameplane-workloads",
		"servicemonitor.monitoring.coreos.com/gameplane-api",
		"servicemonitor.monitoring.coreos.com/gameplane-operator",
	}
	if got := monitoringObjects(t, addonsNamespace); !slices.Equal(got, want) {
		t.Fatalf("monitoring objects = %v, want %v", got, want)
	}
	if kubectlField(ctx, t, "configmap/gameplane-addon-monitoring", "{.data.version}") == "" {
		t.Fatal("the add-on's presence record has no version")
	}

	remove(t)
	envInstance.Eventually(t, time.Minute, func() (bool, string) {
		got := monitoringObjects(t, addonsNamespace)
		return len(got) == 0, fmt.Sprintf("monitoring objects = %v after the uninstall, want none", got)
	})
}
