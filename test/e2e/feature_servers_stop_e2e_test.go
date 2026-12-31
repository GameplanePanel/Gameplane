//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// featureServersVolume reads a file from a stopped server's data volume with a
// short-lived pod under the same identity rules as the game pods.
func featureServersVolume(t *testing.T, server, file string) string {
	t.Helper()
	pods := envInstance.K8s.CoreV1().Pods(featureServersNS)
	yes, no, uid := true, false, int64(1000)
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: server + "-read", Namespace: featureServersNS},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: &no,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: &yes, RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name: "read", Image: "busybox:1.36", Command: []string{"cat", "/data/" + file},
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m")}},
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &no,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
				VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data"}},
			}},
			Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: server + "-data"},
			}}},
		},
	}
	if _, err := pods.Create(t.Context(), pod, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create reader pod: %v", err)
	}
	t.Cleanup(func() {
		if err := pods.Delete(context.WithoutCancel(t.Context()), pod.Name, metav1.DeleteOptions{}); err != nil {
			t.Logf("delete reader pod: %v", err)
		}
	})
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		p, err := pods.Get(t.Context(), pod.Name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return p.Status.Phase == corev1.PodSucceeded, string(p.Status.Phase)
	})
	out, err := pods.GetLogs(pod.Name, &corev1.PodLogOptions{}).DoRaw(t.Context())
	if err != nil {
		t.Fatalf("reader pod logs: %v", err)
	}
	return string(out)
}

func TestFeatureServers_GracefulStop(t *testing.T) {
	t.Parallel()
	stop := map[string]any{"lifecycle": map[string]any{"stop": []any{"save-all", "quit"}}}
	cases := []struct {
		claim string
		spec  func(t *testing.T) map[string]any
	}{
		{"stdin", func(*testing.T) map[string]any {
			return map[string]any{"command": []any{"sh", "-c", featureServersLogger}, "consoleMode": "pty", "capabilities": stop}
		}},
		{"RCON", func(t *testing.T) map[string]any {
			return featureServersFakeGame(t, "source", 25575, map[string]any{"capabilities": stop})
		}},
		{"telnet", func(t *testing.T) map[string]any {
			return featureServersFakeGame(t, "telnet", 8081, map[string]any{"capabilities": stop})
		}},
	}
	for _, tc := range cases {
		t.Run("sequence over "+tc.claim+" saves before the pod scales down", func(t *testing.T) {
			t.Parallel()
			admin := featureAdmin(t)
			// The grace period leaves room for the fake's 8s save.
			name := featureServersStart(t, "stop", tc.spec(t), map[string]any{"stopGracePeriodSeconds": int64(45)})
			// The game must be taking input before the stop means anything.
			if tc.claim == "stdin" {
				envInstance.Eventually(t, time.Minute, func() (bool, string) {
					out, err := envInstance.Kubectl(t.Context(), "exec", "-n", featureServersNS, name+"-0", "-c", "game", "--", "ls", "/data/commands.log")
					return err == nil, out
				})
			} else {
				waitAgentReachableWithin(t, admin, name, 2*time.Minute)
			}
			featureServersEventually(t, admin, http.MethodPost, "/servers/"+name+":stop", nil, http.StatusAccepted)
			waitStatefulSetReplicas(t, featureServersNS, name, 0, 3*time.Minute)
			envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
				_, err := envInstance.K8s.CoreV1().Pods(featureServersNS).Get(t.Context(), name+"-0", metav1.GetOptions{})
				return err != nil, fmt.Sprintf("game pod still present: %v", err)
			})
			log := featureServersLines(featureServersVolume(t, name, "commands.log"))
			log = slices.DeleteFunc(log, func(line string) bool {
				return !slices.Contains([]string{"save-all", "quit", "saved", "sigterm"}, line)
			})
			want := []string{"save-all", "quit", "saved", "sigterm"}
			if !slices.Equal(log, want) {
				t.Fatalf("game received %v, want %v", log, want)
			}
		})
	}
}
