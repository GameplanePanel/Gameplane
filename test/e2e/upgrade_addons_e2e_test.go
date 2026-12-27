//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The upgrade across the split into add-on charts (spec 058, user story 1).
// A panel-only release in its own namespace stands in for an install made
// before the split: it is installed from a copy of the working-tree chart
// that still renders the telemetry receiver and its volume, as the main chart
// did. Upgrading it to the real chart is then the upgrade every install with
// the receiver goes through, without touching the release the rest of the
// bucket uses.
const (
	splitNamespace = "e2e-addons-split"
	splitRelease   = "e2e-split"

	// The release that never had an optional feature on.
	plainNamespace = "e2e-addons-plain"
	plainRelease   = "e2e-plain"

	// The release that had monitoring on.
	splitMonitoringNamespace = "e2e-addons-monitoring"
	splitMonitoringRelease   = "e2e-monitoring"
)

// legacyReceiverTemplate is what the main chart rendered for the receiver
// before the split, reduced to the volume and the Deployment that uses it.
const legacyReceiverTemplate = `apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: gameplane-telemetry-receiver-data
  namespace: {{ .Release.Namespace }}
  labels: {{- include "gameplane.labels" . | nindent 4 }}
spec:
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 1Gi
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: gameplane-telemetry-receiver
  namespace: {{ .Release.Namespace }}
  labels: {{- include "gameplane.labels" . | nindent 4 }}
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels: { app.kubernetes.io/name: gameplane-telemetry-receiver }
  template:
    metadata:
      labels:
        app.kubernetes.io/name: gameplane-telemetry-receiver
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        fsGroup: 65532
        seccompProfile: { type: RuntimeDefault }
      containers:
        - name: receiver
          image: {{ include "gameplane.componentImage" (list . "telemetry-receiver") }}
          env:
            - { name: LISTEN_ADDR, value: ":8080" }
            - { name: DATA_DIR, value: "/data" }
          ports:
            - { name: http, containerPort: 8080 }
          readinessProbe: { httpGet: { path: /healthz, port: http }, initialDelaySeconds: 2 }
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: { drop: [ALL] }
          volumeMounts:
            - { name: data, mountPath: /data }
      volumes:
        - name: data
          persistentVolumeClaim:
            claimName: gameplane-telemetry-receiver-data
`

// splitPanel is the release under test.
type splitPanel struct {
	t         *testing.T
	env       *Env // the cluster it runs on
	namespace string
	release   string
	chart     string // the working-tree main chart
	tag       string
}

func newSplitPanel(t *testing.T, namespace, release string) *splitPanel {
	t.Helper()
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	return &splitPanel{t: t, env: envInstance, namespace: namespace, release: release, chart: filepath.Join("..", "..", "charts", "gameplane"), tag: tag}
}

func (p *splitPanel) helm(args ...string) (string, error) {
	args = append(args, "--namespace", p.namespace, "--kube-context", p.env.Context)
	out, err := exec.CommandContext(p.t.Context(), "helm", args...).CombinedOutput()
	return string(out), err
}

// legacyChart is a copy of the main chart with one more template, which
// stands in for a feature the main chart rendered before the split.
func (p *splitPanel) legacyChart(template string) string {
	t := p.t
	t.Helper()
	legacy := filepath.Join(t.TempDir(), "gameplane")
	if err := os.CopyFS(legacy, os.DirFS(p.chart)); err != nil {
		t.Fatalf("copy the main chart: %v", err)
	}
	// The chart before the split has no hand-over step. Left in, it would give
	// the objects to the add-ons again on the way back.
	if err := os.Remove(filepath.Join(legacy, "templates", "handover-hook.yaml")); err != nil {
		t.Fatalf("remove the hand-over step: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "templates", "legacy-feature.yaml"), []byte(template), 0o600); err != nil {
		t.Fatalf("write the legacy template: %v", err)
	}
	return legacy
}

func (p *splitPanel) install(chart string) {
	t := p.t
	t.Helper()
	t.Cleanup(func() {
		// On CI, keep a failed install for the workflow's failure dump.
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		for _, release := range []string{receiverRelease, monitoringRelease, p.release} {
			_ = exec.CommandContext(ctx, "helm", "uninstall", release, "--namespace", p.namespace,
				"--kube-context", envInstance.Context, "--ignore-not-found", "--wait", "--timeout", "2m").Run()
		}
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(ctx, p.namespace, metav1.DeleteOptions{})
	})
	if out, err := p.helm("install", p.release, chart, "--create-namespace",
		"--set", "image.registry=gameplane-test,image.tag="+p.tag+",operator.enabled=false,api.standalone=true,api.db.driver=sqlite,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false",
		"--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("install release %s: %v\n%s", p.release, err, out)
	}
}

func (p *splitPanel) volume() *corev1.PersistentVolumeClaim {
	p.t.Helper()
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(p.namespace).Get(p.t.Context(), receiverVolume, metav1.GetOptions{})
	if err != nil {
		p.t.Fatalf("get the receiver volume: %v", err)
	}
	return claim
}

func (p *splitPanel) revision() string {
	p.t.Helper()
	out, err := p.helm("history", p.release, "--max", "1", "-o", "json")
	if err != nil {
		p.t.Fatalf("helm history: %v\n%s", err, out)
	}
	return strings.TrimSpace(out)
}

// handsOver reports whether the release's last install or upgrade carried the
// hand-over step.
func (p *splitPanel) handsOver() bool {
	p.t.Helper()
	out, err := p.helm("get", "hooks", p.release)
	if err != nil {
		p.t.Fatalf("helm get hooks: %v\n%s", err, out)
	}
	return strings.Contains(out, "gameplane-handover")
}

func (p *splitPanel) requireAPIAvailable() {
	p.t.Helper()
	envInstance.Eventually(p.t, 3*time.Minute, func() (bool, string) {
		d, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(p.t.Context(), "gameplane-api", metav1.GetOptions{})
		if err != nil {
			return false, fmt.Sprintf("get the API Deployment: %v", err)
		}
		return d.Status.AvailableReplicas >= 1 && d.Status.UpdatedReplicas == d.Status.Replicas,
			fmt.Sprintf("API Deployment status = %+v, want it available", d.Status)
	})
}

// TestAddon_UpgradeSplit_TelemetryReceiver upgrades an install that has the
// telemetry receiver from the chart before the split to the chart after it.
// The subtests share the release, so they run in order:
//
//   - the upgrade is refused while the old setting is on, and changes nothing;
//   - with the setting gone, the upgrade keeps the receiver's volume and marks
//     it for the add-on, and removes the receiver itself;
//   - the panel runs in between, and a second upgrade changes nothing more;
//   - the add-on's install takes the same volume over.
//
// No admin login: the panel is checked through its Deployment.
func TestAddon_UpgradeSplit_TelemetryReceiver(t *testing.T) {
	t.Parallel()
	p := newSplitPanel(t, splitNamespace, splitRelease)
	p.install(p.legacyChart(legacyReceiverTemplate))

	before := p.volume()
	if before.Annotations["meta.helm.sh/release-name"] != p.release {
		t.Fatalf("volume annotations = %v, want it owned by release %s before the upgrade", before.Annotations, p.release)
	}
	firstRevision := p.revision()

	t.Run("old_setting_refuses_the_upgrade", func(t *testing.T) {
		out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--set", "api.telemetry.receiver.enabled=true")
		if err == nil {
			t.Fatalf("the upgrade with the old setting on succeeded\n%s", out)
		}
		for _, want := range []string{
			"api.telemetry.receiver.enabled=true",
			"helm install gameplane-telemetry-receiver oci://ghcr.io/gameplanepanel/charts/gameplane-telemetry-receiver",
			"-n " + p.namespace,
			"docs/upgrades/split-charts.md",
		} {
			if !strings.Contains(out, want) {
				t.Fatalf("refusal lacks %q:\n%s", want, out)
			}
		}
		// Nothing changed: no new revision, the volume and the receiver untouched.
		if got := p.revision(); got != firstRevision {
			t.Fatalf("release history = %s after the refusal, want %s", got, firstRevision)
		}
		if got := p.volume(); got.ResourceVersion != before.ResourceVersion {
			t.Fatalf("volume resourceVersion = %s after the refusal, want %s", got.ResourceVersion, before.ResourceVersion)
		}
		if _, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(t.Context(), receiverRelease, metav1.GetOptions{}); err != nil {
			t.Fatalf("the receiver must still run after a refused upgrade: %v", err)
		}
	})

	var handedOver *corev1.PersistentVolumeClaim
	t.Run("upgrade_keeps_and_hands_over_the_volume", func(t *testing.T) {
		if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("upgrade to the chart after the split: %v\n%s", err, out)
		}
		if !p.handsOver() {
			t.Fatal("the upgrade had no hand-over step, want one for the receiver's volume")
		}
		handedOver = p.volume()
		if handedOver.UID != before.UID || handedOver.Spec.VolumeName != before.Spec.VolumeName {
			t.Fatalf("volume = uid %s on %s, want the same volume, uid %s on %s",
				handedOver.UID, handedOver.Spec.VolumeName, before.UID, before.Spec.VolumeName)
		}
		for key, want := range map[string]string{
			"helm.sh/resource-policy":         "keep",
			"meta.helm.sh/release-name":       receiverRelease,
			"meta.helm.sh/release-namespace":  p.namespace,
			"argocd.argoproj.io/sync-options": "Prune=false",
			"gameplane.local/handed-over-to":  receiverRelease,
		} {
			if got := handedOver.Annotations[key]; got != want {
				t.Fatalf("volume annotation %s = %q, want %q (all: %v)", key, got, want, handedOver.Annotations)
			}
		}
		// The receiver itself is not handed over: the add-on creates it again.
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			_, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(t.Context(), receiverRelease, metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("get the receiver Deployment: %v, want it gone", err)
		})
	})

	t.Run("panel_runs_and_a_second_upgrade_changes_nothing", func(t *testing.T) {
		p.requireAPIAvailable()
		if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("second upgrade: %v\n%s", err, out)
		}
		if p.handsOver() {
			t.Fatal("the second upgrade still had a hand-over step")
		}
		// Not the resourceVersion: Kubernetes updates the claim's status by
		// itself once the receiver's Pod is gone.
		got := p.volume()
		if got.UID != handedOver.UID || !equality.Semantic.DeepEqual(got.Spec, handedOver.Spec) ||
			!equality.Semantic.DeepEqual(got.Labels, handedOver.Labels) ||
			!equality.Semantic.DeepEqual(got.Annotations, handedOver.Annotations) ||
			!equality.Semantic.DeepEqual(got.Finalizers, handedOver.Finalizers) ||
			!equality.Semantic.DeepEqual(got.OwnerReferences, handedOver.OwnerReferences) {
			t.Fatalf("volume = %+v after a second upgrade, want it unchanged from %+v: the hand-over runs once", got, handedOver)
		}
		p.requireAPIAvailable()
	})

	t.Run("addon_takes_the_volume_over", func(t *testing.T) {
		chart := addonChartDir(receiverRelease)
		if out, err := exec.CommandContext(t.Context(), "helm", "dependency", "build", chart).CombinedOutput(); err != nil {
			t.Fatalf("helm dependency build: %v\n%s", err, out)
		}
		if out, err := p.helm("install", receiverRelease, chart,
			"--set", "image.registry=gameplane-test,image.tag="+p.tag, "--wait", "--timeout", "5m"); err != nil {
			t.Fatalf("install the add-on over the kept volume: %v\n%s", err, out)
		}
		got := p.volume()
		if got.UID != before.UID || got.Spec.VolumeName != before.Spec.VolumeName {
			t.Fatalf("volume = uid %s on %s after the add-on install, want the one from before the split, uid %s on %s",
				got.UID, got.Spec.VolumeName, before.UID, before.Spec.VolumeName)
		}
		d, err := envInstance.K8s.AppsV1().Deployments(p.namespace).Get(t.Context(), receiverRelease, metav1.GetOptions{})
		if err != nil || d.Status.AvailableReplicas < 1 {
			t.Fatalf("receiver Deployment after the add-on install: %v, status %+v", err, d.Status)
		}
		if d.Annotations["meta.helm.sh/release-name"] != receiverRelease {
			t.Fatalf("receiver Deployment annotations = %v, want it owned by the add-on release", d.Annotations)
		}
		if _, err := envInstance.K8s.CoreV1().ConfigMaps(p.namespace).Get(t.Context(), "gameplane-addon-telemetry-receiver", metav1.GetOptions{}); err != nil {
			t.Fatalf("the add-on's presence record: %v", err)
		}
	})
}

// TestAddon_UpgradeSplit_NothingToMove upgrades an install that never turned
// an optional feature on, with its values unchanged (SC-005): the upgrade is
// not refused, has no hand-over step, and keeps the panel's own data volume.
func TestAddon_UpgradeSplit_NothingToMove(t *testing.T) {
	t.Parallel()
	p := newSplitPanel(t, plainNamespace, plainRelease)
	p.install(p.chart)

	const apiVolume = "gameplane-api-data"
	claims := envInstance.K8s.CoreV1().PersistentVolumeClaims(p.namespace)
	before, err := claims.Get(t.Context(), apiVolume, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the API volume: %v", err)
	}
	if out, err := p.helm("upgrade", p.release, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
		t.Fatalf("upgrade with unchanged values: %v\n%s", err, out)
	}
	if p.handsOver() {
		t.Fatal("the upgrade had a hand-over step, want none when nothing moves")
	}
	p.requireAPIAvailable()

	after, err := claims.List(t.Context(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list the volumes: %v", err)
	}
	found := false
	for _, claim := range after.Items {
		if owner := claim.Annotations["gameplane.local/handed-over-to"]; owner != "" {
			t.Fatalf("volume %s was handed over to %s, want nothing handed over", claim.Name, owner)
		}
		if claim.Name == apiVolume {
			found = true
			if claim.UID != before.UID || claim.Annotations["meta.helm.sh/release-name"] != p.release {
				t.Fatalf("API volume = uid %s with annotations %v, want uid %s still owned by %s",
					claim.UID, claim.Annotations, before.UID, p.release)
			}
		}
	}
	if !found {
		t.Fatal("the API volume is gone after the upgrade")
	}
}
