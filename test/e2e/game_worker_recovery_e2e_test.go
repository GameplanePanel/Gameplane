//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
)

const recoveryPoolNS = "gameplane-games"

type boundRecoveryGame struct {
	name, node, pool, marker string
	pvcUID, pvUID            types.UID
	pvName                   string
}

// Run before the worker-policy rollout. The Kind local-path helper needs to
// provision the two volumes before their dedicated NoSchedule taints exist.
func prepareBoundRecoveryGame(t *testing.T, name, node, pool string) boundRecoveryGame {
	t.Helper()
	e, ctx := envInstance, t.Context()
	k := e.K8s.CoreV1()
	worker, err := k.Nodes().Get(ctx, node, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	hostname, arch := worker.Labels[corev1.LabelHostname], worker.Labels[corev1.LabelArchStable]
	if hostname == "" || arch == "" {
		t.Fatalf("worker %s lacks hostname or architecture", node)
	}
	applyBusyboxTemplate(t, name)
	templatePatch := fmt.Sprintf(`{"spec":{"requiredNodeArchitecture":%q,"storage":{"size":"64Mi","mountPath":"/data"},"security":{"runAsUser":65532,"runAsGroup":65532,"fsGroup":65532},"resources":{"requests":{"cpu":"25m","memory":"16Mi"},"limits":{"memory":"32Mi"}}}}`, arch)
	if _, err := e.Dyn.Resource(gameTemplateGVR).Patch(ctx, name, types.MergePatchType, []byte(templatePatch), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	servers := e.Dyn.Resource(gameServerGVR).Namespace(recoveryPoolNS)
	game := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "GameServer",
		"metadata": map[string]any{"namespace": recoveryPoolNS, "name": name},
		"spec":     map[string]any{"templateRef": map[string]any{"name": name}, "nodeSelector": map[string]any{corev1.LabelHostname: hostname}},
	}}
	if _, err := servers.Create(ctx, game, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = servers.Delete(context.Background(), name, metav1.DeleteOptions{}) })
	e.Eventually(t, 2*time.Minute, func() (bool, string) {
		pod, err := k.Pods(recoveryPoolNS).Get(ctx, name+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		ready, err := e.PodIsReady(ctx, recoveryPoolNS, pod.Name)
		return err == nil && ready && pod.Spec.NodeName == node && pod.Spec.NodeSelector[corev1.LabelArchStable] == arch, "waiting for the original game and volume on " + node
	})
	pvc, err := k.PersistentVolumeClaims(recoveryPoolNS).Get(ctx, name+"-data", metav1.GetOptions{})
	if err != nil || pvc.Status.Phase != corev1.ClaimBound {
		t.Fatalf("getting bound PVC for %s: %v", name, err)
	}
	pv, err := k.PersistentVolumes().Get(ctx, pvc.Spec.VolumeName, metav1.GetOptions{})
	if err != nil || pv.Spec.NodeAffinity == nil || pv.Spec.NodeAffinity.Required == nil {
		t.Fatalf("expected a topology-bound PV for %s: %v", name, err)
	}
	terms := pv.Spec.NodeAffinity.Required.NodeSelectorTerms
	if len(terms) != 1 || !slices.ContainsFunc(terms[0].MatchExpressions, func(r corev1.NodeSelectorRequirement) bool {
		return r.Key == corev1.LabelHostname && r.Operator == corev1.NodeSelectorOpIn && slices.Equal(r.Values, []string{hostname})
	}) {
		t.Fatalf("PV %s is not confined to %s: %+v", pv.Name, node, terms)
	}
	fixture := boundRecoveryGame{name: name, node: node, pool: pool, marker: "original world bytes for " + name, pvcUID: pvc.UID, pvUID: pv.UID, pvName: pv.Name}
	writeMarker := func(value string) {
		t.Helper()
		out, err := e.Kubectl(ctx, "-n", recoveryPoolNS, "exec", name+"-0", "-c", "game", "--", "sh", "-ec",
			`printf %s "$1" > /data/worker-marker; sync; printf %s "$1" | cmp - /data/worker-marker`, "write-marker", value)
		if err != nil {
			t.Fatalf("seed marker on %s: %v %s", name, err, out)
		}
	}
	writeMarker(fixture.marker)
	if pool == "games" {
		ensureResticRepo(t)
		// A named recovery plan preserves the target's explicit suspend.
		backup := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1", "kind": "Backup",
			"metadata": map[string]any{"namespace": recoveryPoolNS, "name": name + "-backup"},
			"spec": map[string]any{"serverRef": map[string]any{"name": name}, "repoRef": map[string]any{"name": "e2e-restic-creds", "key": "repo"},
				"strategy": "restic-snapshot", "volumePolicy": "all-data", "quiesce": false},
		}}
		backups := e.Dyn.Resource(backupGVR).Namespace(recoveryPoolNS)
		if _, err := backups.Create(ctx, backup, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = backups.Delete(context.Background(), backup.GetName(), metav1.DeleteOptions{}) })
		if waitBackupSucceeded(t, recoveryPoolNS, backup.GetName(), 4*time.Minute) == "" {
			t.Fatal("backup completed without a Restic snapshot ID")
		}
		writeMarker("overwritten after backup")
	}
	fixture.stop(t)
	return fixture
}

func (g boundRecoveryGame) stop(t *testing.T) {
	t.Helper()
	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(recoveryPoolNS).Patch(t.Context(), g.name, types.MergePatchType,
		[]byte(`{"spec":{"suspend":true}}`), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		ss, err := envInstance.K8s.AppsV1().StatefulSets(recoveryPoolNS).Get(t.Context(), g.name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		_, err = envInstance.K8s.CoreV1().Pods(recoveryPoolNS).Get(t.Context(), g.name+"-0", metav1.GetOptions{})
		return ss.Spec.Replicas != nil && *ss.Spec.Replicas == 0 && ss.Status.Replicas == 0 && apierrors.IsNotFound(err), "waiting for " + g.name + " to drain"
	})
}

func checkBoundPoolRecovery(t *testing.T, key string, restore, wipe boundRecoveryGame) {
	t.Helper()
	e, ctx := envInstance, t.Context()
	for _, g := range []boundRecoveryGame{restore, wipe} {
		if out, err := e.Kubectl(ctx, "taint", "node", g.node, key+"="+g.pool+":NoSchedule"); err != nil {
			t.Fatalf("taint disposable worker: %v %s", err, out)
		}
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if out, err := e.Kubectl(cleanup, "taint", "node", g.node, key+":NoSchedule-"); err != nil {
				t.Errorf("restore worker taints: %v %s", err, out)
			}
		})
	}
	// Both potentially short-lived Job Pods must be observed before the CR
	// controllers clean them up. They mount independent, uniquely named PVCs.
	waitRestoreWorker := restore.watchWorker(t, key, "restore-"+restore.name)
	waitWipeWorker := wipe.watchWorker(t, key, wipe.name+"-wipe")
	createRestore(t, recoveryPoolNS, restore.name, restore.name, restore.name+"-backup")
	servers := e.Dyn.Resource(gameServerGVR).Namespace(recoveryPoolNS)
	token := "erase-" + wipe.name
	patch := fmt.Sprintf(`{"metadata":{"annotations":{"gameplane.local/wipe-data-requested":%q}}}`, token)
	if _, err := servers.Patch(ctx, wipe.name, types.MergePatchType, []byte(patch), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	waitRestoreWorker()
	waitWipeWorker()
	waitRestoreSucceeded(t, recoveryPoolNS, restore.name, 4*time.Minute)
	e.Eventually(t, 2*time.Minute, func() (bool, string) {
		g, err := servers.Get(ctx, wipe.name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		return g.GetAnnotations()["gameplane.local/wipe-data-completed"] == token, "waiting for the independent wipe acknowledgment"
	})
	// A successful wipe resumes by design. Park the disposable server again
	// before mounting its PVC read-only. Its busybox game only sleeps.
	wipe.stop(t)
	restore.verifyVolume(t, key, `printf %s "$1" | cmp - /data/worker-marker`)
	wipe.verifyVolume(t, key, `contents=$(ls -A /data) && test -z "$contents"`)
}

func (g boundRecoveryGame) watchWorker(t *testing.T, key, job string) func() {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	t.Cleanup(cancel)
	pods, err := envInstance.K8s.CoreV1().Pods(recoveryPoolNS).Watch(ctx, metav1.ListOptions{LabelSelector: "job-name=" + job})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pods.Stop)
	return func() {
		t.Helper()
		for event := range pods.ResultChan() {
			pod, ok := event.Object.(*corev1.Pod)
			if !ok || pod.Spec.NodeName == "" {
				continue
			}
			owner := metav1.GetControllerOf(pod)
			claim := slices.ContainsFunc(pod.Spec.Volumes, func(v corev1.Volume) bool {
				return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == g.name+"-data"
			})
			expected := corev1.Toleration{Key: key, Value: g.pool, Operator: corev1.TolerationOpEqual, Effect: corev1.TaintEffectNoSchedule}
			if owner == nil || owner.Kind != "Job" || owner.Name != job || !claim || pod.Spec.NodeName != g.node ||
				pod.Spec.NodeSelector[key] != "" || pod.Spec.NodeSelector[corev1.LabelHostname] != "" || pod.Spec.NodeSelector[corev1.LabelArchStable] != "" ||
				!slices.Contains(pod.Spec.Tolerations, expected) {
				t.Fatalf("%s worker %s: owner=%v originalClaim=%t node=%s selectors=%v tolerations=%v", job, pod.Name, owner, claim, pod.Spec.NodeName, pod.Spec.NodeSelector, pod.Spec.Tolerations)
			}
			return
		}
		t.Fatalf("no scheduled worker observed for %s on %s: %v", job, g.node, ctx.Err())
	}
}

func (g boundRecoveryGame) verifyVolume(t *testing.T, key, check string) {
	t.Helper()
	e, ctx := envInstance, t.Context()
	k := e.K8s.CoreV1()
	e.Eventually(t, time.Minute, func() (bool, string) {
		game, err := e.Dyn.Resource(gameServerGVR).Namespace(recoveryPoolNS).Get(ctx, g.name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		stopped, _, _ := unstructured.NestedBool(game.Object, "spec", "suspend")
		return stopped && game.GetAnnotations()["operations.gameplane.local/owner"] == "" && game.GetAnnotations()["restore.gameplane.local/owner"] == "", "waiting for suspended game and released recovery ownership"
	})
	pvc, err := k.PersistentVolumeClaims(recoveryPoolNS).Get(ctx, g.name+"-data", metav1.GetOptions{})
	if err != nil || pvc.UID != g.pvcUID || pvc.Spec.VolumeName != g.pvName {
		t.Fatalf("original PVC for %s changed: %v", g.name, err)
	}
	pv, err := k.PersistentVolumes().Get(ctx, g.pvName, metav1.GetOptions{})
	if err != nil || pv.UID != g.pvUID || pv.Spec.ClaimRef == nil || pv.Spec.ClaimRef.UID != g.pvcUID {
		t.Fatalf("original PV %s changed: %v", g.pvName, err)
	}
	pods := k.Pods(recoveryPoolNS)
	if _, err := pods.Get(ctx, g.name+"-0", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected %s to remain stopped before data verification: %v", g.name, err)
	}
	verifier := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: g.name + "-verify", Namespace: recoveryPoolNS}, Spec: corev1.PodSpec{
		RestartPolicy: corev1.RestartPolicyNever, AutomountServiceAccountToken: ptr.To(false),
		Tolerations: []corev1.Toleration{{Key: key, Value: g.pool, Operator: corev1.TolerationOpEqual, Effect: corev1.TaintEffectNoSchedule}},
		Containers: []corev1.Container{{Name: "verify", Image: "busybox:1.36", Command: []string{"sh", "-ec", check, "verify", g.marker},
			VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data", ReadOnly: true}},
			SecurityContext: &corev1.SecurityContext{RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(int64(65532)), AllowPrivilegeEscalation: ptr.To(false),
				Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}, SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}}}},
		Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvc.Name, ReadOnly: true}}}},
	}}
	if _, err := pods.Create(ctx, verifier, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pods.Delete(context.Background(), verifier.Name, metav1.DeleteOptions{}) })
	e.Eventually(t, time.Minute, func() (bool, string) {
		p, err := pods.Get(ctx, verifier.Name, metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		if p.Status.Phase == corev1.PodFailed {
			t.Fatalf("data verification failed for %s on %s: %+v", g.pvName, p.Spec.NodeName, p.Status.ContainerStatuses)
		}
		return p.Spec.NodeName == g.node && p.Status.Phase == corev1.PodSucceeded, fmt.Sprintf("verifier %s: %s on %s", p.Name, p.Status.Phase, p.Spec.NodeName)
	})
}
