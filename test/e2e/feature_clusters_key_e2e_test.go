//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/GameplanePanel/gameplane/pki"
)

const featureClustersKeyCert = "feature-clusters-key-cert"

// featureClustersKeyPod runs a standalone API over a writable key directory,
// so that a key could be generated, plus a container to inspect it with.
// seed, when set, is the size of a key file written before the API starts.
func featureClustersKeyPod(name, image string, provisioned bool, seed int) *corev1.Pod {
	psc, sc := recoverySecurity()
	no := false
	args := []string{"--standalone", "--panel-key-file=/keys/panel.key", "--pki-dir=/pki", "--db-driver=sqlite",
		"--db-dsn=file:/data/gameplane.db?_pragma=journal_mode(WAL)"}
	if provisioned {
		args = append(args, "--panel-key-provisioned")
	}
	mounts := []corev1.VolumeMount{{Name: "data", MountPath: "/data"}, {Name: "keys", MountPath: "/keys"}}
	apiMounts := append(slices.Clone(mounts), corev1.VolumeMount{Name: "pki", MountPath: "/pki", ReadOnly: true})
	empty := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: &no, SecurityContext: psc,
		Volumes: []corev1.Volume{{Name: "data", VolumeSource: empty}, {Name: "keys", VolumeSource: empty},
			{Name: "pki", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: featureClustersKeyCert}}}},
		Containers: []corev1.Container{
			{Name: "api", Image: image, ImagePullPolicy: corev1.PullIfNotPresent, Command: []string{"/api"}, Args: args,
				SecurityContext: sc, VolumeMounts: apiMounts,
				ReadinessProbe: &corev1.Probe{PeriodSeconds: 1, ProbeHandler: corev1.ProbeHandler{
					HTTPGet: &corev1.HTTPGetAction{Path: "/healthz", Port: intstr.FromInt32(8081)}}}},
			{Name: "inspect", Image: "busybox:1.36", Command: []string{"sleep", "900"}, SecurityContext: sc, VolumeMounts: mounts},
		},
	}}
	if seed > 0 {
		pod.Spec.InitContainers = []corev1.Container{{Name: "seed", Image: "busybox:1.36", SecurityContext: sc, VolumeMounts: mounts,
			Command: []string{"sh", "-c", fmt.Sprintf("head -c %d /dev/urandom > /keys/panel.key && chmod 600 /keys/panel.key", seed)}}}
	}
	return pod
}

func TestFeatureClusters_ProvisionedKey(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	ns := "e2e-fc-key-" + featureClustersSuffix()
	namespaces := envInstance.K8s.CoreV1().Namespaces()
	if _, err := namespaces.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = namespaces.Delete(context.Background(), ns, metav1.DeleteOptions{}) })
	deploy, err := envInstance.K8s.AppsV1().Deployments("gameplane-system").Get(ctx, "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// The API does not start without a certificate.
	featureAccessCertificate(t, ns, featureClustersKeyCert, pki.Request{
		Identity: pki.Identity{Role: pki.RoleAPI}, DNSNames: []string{"gameplane-api"}, Serves: true, Calls: true})
	image := ""
	for _, c := range deploy.Spec.Template.Spec.Containers {
		if c.Name == "api" {
			image = c.Image
		}
	}
	pods := envInstance.K8s.CoreV1().Pods(ns)

	// ready is true for a pod whose API serves; exit is its exit code once it stops.
	start := func(t *testing.T, pod *corev1.Pod) (ready bool, exit int32) {
		t.Helper()
		if _, err := pods.Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			live, err := pods.Get(t.Context(), pod.Name, metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			running := false
			for _, c := range live.Status.ContainerStatuses {
				if c.Name == "inspect" {
					running = c.State.Running != nil
				}
			}
			for _, c := range live.Status.ContainerStatuses {
				if c.Name != "api" || !running {
					continue
				}
				if c.State.Terminated != nil {
					ready, exit = false, c.State.Terminated.ExitCode
					return true, ""
				}
				if c.Ready {
					ready = true
					return true, ""
				}
			}
			return false, "API neither ready nor stopped, phase " + string(live.Status.Phase)
		})
		return ready, exit
	}
	inspect := func(t *testing.T, pod, script string) string {
		t.Helper()
		out, err := envInstance.Kubectl(t.Context(), "exec", "-n", ns, pod, "-c", "inspect", "--", "sh", "-c", script)
		if err != nil {
			t.Fatalf("inspect %s: %v %s", pod, err, out)
		}
		return strings.TrimSpace(out)
	}
	refused := func(t *testing.T, pod *corev1.Pod, reason string) {
		t.Helper()
		if ready, exit := start(t, pod); ready || exit == 0 {
			t.Fatalf("API started with a bad provisioned key: ready=%v exit=%d", ready, exit)
		}
		logs, err := pods.GetLogs(pod.Name, &corev1.PodLogOptions{Container: "api"}).DoRaw(t.Context())
		if err != nil || !strings.Contains(string(logs), reason) {
			t.Fatalf("API did not stop because %q: %s (%v)", reason, logs, err)
		}
	}

	t.Run("generated and 32 byte provisioned keys start", func(t *testing.T) {
		for _, pod := range []*corev1.Pod{
			featureClustersKeyPod("generated", image, false, 0),
			featureClustersKeyPod("provisioned", image, true, 32),
		} {
			if ready, exit := start(t, pod); !ready {
				t.Fatalf("%s: API stopped with exit %d", pod.Name, exit)
			}
			if size := inspect(t, pod.Name, "wc -c < /keys/panel.key"); size != "32" {
				t.Fatalf("%s: key size %s, want 32", pod.Name, size)
			}
		}
	})
	t.Run("a missing provisioned key fails and none is generated", func(t *testing.T) {
		refused(t, featureClustersKeyPod("missing", image, true, 0), "provisioned management key is missing")
		if files := inspect(t, "missing", "ls -A /keys"); files != "" {
			t.Fatalf("the API wrote into the key directory: %s", files)
		}
	})
	t.Run("a provisioned key that is not 32 bytes fails and is kept", func(t *testing.T) {
		refused(t, featureClustersKeyPod("short", image, true, 16), "exactly 32 bytes")
		if size := inspect(t, "short", "wc -c < /keys/panel.key"); size != "16" {
			t.Fatalf("the API replaced the provisioned key: size %s", size)
		}
	})
}
