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
	t     *testing.T
	chart string // the working-tree main chart
	tag   string
}

func (p *splitPanel) helm(args ...string) (string, error) {
	args = append(args, "--namespace", splitNamespace, "--kube-context", envInstance.Context)
	out, err := exec.CommandContext(p.t.Context(), "helm", args...).CombinedOutput()
	return string(out), err
}

// installLegacy installs the release from a chart that still holds the receiver.
func (p *splitPanel) installLegacy() {
	t := p.t
	t.Helper()
	legacy := filepath.Join(t.TempDir(), "gameplane")
	if err := os.CopyFS(legacy, os.DirFS(p.chart)); err != nil {
		t.Fatalf("copy the main chart: %v", err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "templates", "legacy-receiver.yaml"), []byte(legacyReceiverTemplate), 0o600); err != nil {
		t.Fatalf("write the legacy receiver template: %v", err)
	}
	t.Cleanup(func() {
		// On CI, keep a failed install for the workflow's failure dump.
		if t.Failed() && os.Getenv("GITHUB_ACTIONS") == "true" {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		for _, release := range []string{receiverRelease, splitRelease} {
			_ = exec.CommandContext(ctx, "helm", "uninstall", release, "--namespace", splitNamespace,
				"--kube-context", envInstance.Context, "--ignore-not-found", "--wait", "--timeout", "2m").Run()
		}
		_ = envInstance.K8s.CoreV1().Namespaces().Delete(ctx, splitNamespace, metav1.DeleteOptions{})
	})
	if out, err := p.helm("install", splitRelease, legacy, "--create-namespace",
		"--set", "image.registry=gameplane-test,image.tag="+p.tag+",operator.enabled=false,api.standalone=true,web.enabled=false,ingress.enabled=false,crds.autoApply.enabled=false",
		"--wait", "--timeout", "5m"); err != nil {
		t.Fatalf("install the release from before the split: %v\n%s", err, out)
	}
}

func (p *splitPanel) volume() *corev1.PersistentVolumeClaim {
	p.t.Helper()
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(splitNamespace).Get(p.t.Context(), receiverVolume, metav1.GetOptions{})
	if err != nil {
		p.t.Fatalf("get the receiver volume: %v", err)
	}
	return claim
}

func (p *splitPanel) revision() string {
	p.t.Helper()
	out, err := p.helm("history", splitRelease, "--max", "1", "-o", "json")
	if err != nil {
		p.t.Fatalf("helm history: %v\n%s", err, out)
	}
	return strings.TrimSpace(out)
}

func (p *splitPanel) requireAPIAvailable() {
	p.t.Helper()
	envInstance.Eventually(p.t, 3*time.Minute, func() (bool, string) {
		d, err := envInstance.K8s.AppsV1().Deployments(splitNamespace).Get(p.t.Context(), "gameplane-api", metav1.GetOptions{})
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
	tag := envInstance.Tag
	if tag == "" {
		tag = "e2e"
	}
	p := &splitPanel{t: t, chart: filepath.Join("..", "..", "charts", "gameplane"), tag: tag}
	p.installLegacy()

	before := p.volume()
	if before.Annotations["meta.helm.sh/release-name"] != splitRelease {
		t.Fatalf("volume annotations = %v, want it owned by release %s before the upgrade", before.Annotations, splitRelease)
	}
	firstRevision := p.revision()

	t.Run("old_setting_refuses_the_upgrade", func(t *testing.T) {
		out, err := p.helm("upgrade", splitRelease, p.chart, "--reuse-values", "--set", "api.telemetry.receiver.enabled=true")
		if err == nil {
			t.Fatalf("the upgrade with the old setting on succeeded\n%s", out)
		}
		for _, want := range []string{
			"api.telemetry.receiver.enabled=true",
			"helm install gameplane-telemetry-receiver oci://ghcr.io/gameplanepanel/charts/gameplane-telemetry-receiver",
			"-n " + splitNamespace,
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
		if _, err := envInstance.K8s.AppsV1().Deployments(splitNamespace).Get(t.Context(), receiverRelease, metav1.GetOptions{}); err != nil {
			t.Fatalf("the receiver must still run after a refused upgrade: %v", err)
		}
	})

	var handedOver *corev1.PersistentVolumeClaim
	t.Run("upgrade_keeps_and_hands_over_the_volume", func(t *testing.T) {
		if out, err := p.helm("upgrade", splitRelease, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("upgrade to the chart after the split: %v\n%s", err, out)
		}
		handedOver = p.volume()
		if handedOver.UID != before.UID || handedOver.Spec.VolumeName != before.Spec.VolumeName {
			t.Fatalf("volume = uid %s on %s, want the same volume, uid %s on %s",
				handedOver.UID, handedOver.Spec.VolumeName, before.UID, before.Spec.VolumeName)
		}
		for key, want := range map[string]string{
			"helm.sh/resource-policy":         "keep",
			"meta.helm.sh/release-name":       receiverRelease,
			"meta.helm.sh/release-namespace":  splitNamespace,
			"argocd.argoproj.io/sync-options": "Prune=false",
			"gameplane.local/handed-over-to":  receiverRelease,
		} {
			if got := handedOver.Annotations[key]; got != want {
				t.Fatalf("volume annotation %s = %q, want %q (all: %v)", key, got, want, handedOver.Annotations)
			}
		}
		// The receiver itself is not handed over: the add-on creates it again.
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			_, err := envInstance.K8s.AppsV1().Deployments(splitNamespace).Get(t.Context(), receiverRelease, metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("get the receiver Deployment: %v, want it gone", err)
		})
	})

	t.Run("panel_runs_and_a_second_upgrade_changes_nothing", func(t *testing.T) {
		p.requireAPIAvailable()
		if out, err := p.helm("upgrade", splitRelease, p.chart, "--reuse-values", "--wait", "--timeout", "6m"); err != nil {
			t.Fatalf("second upgrade: %v\n%s", err, out)
		}
		if got := p.volume(); got.ResourceVersion != handedOver.ResourceVersion {
			t.Fatalf("volume resourceVersion = %s after a second upgrade, want %s: the hand-over runs once",
				got.ResourceVersion, handedOver.ResourceVersion)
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
		d, err := envInstance.K8s.AppsV1().Deployments(splitNamespace).Get(t.Context(), receiverRelease, metav1.GetOptions{})
		if err != nil || d.Status.AvailableReplicas < 1 {
			t.Fatalf("receiver Deployment after the add-on install: %v, status %+v", err, d.Status)
		}
		if d.Annotations["meta.helm.sh/release-name"] != receiverRelease {
			t.Fatalf("receiver Deployment annotations = %v, want it owned by the add-on release", d.Annotations)
		}
		if _, err := envInstance.K8s.CoreV1().ConfigMaps(splitNamespace).Get(t.Context(), "gameplane-addon-telemetry-receiver", metav1.GetOptions{}); err != nil {
			t.Fatalf("the add-on's presence record: %v", err)
		}
	})
}
