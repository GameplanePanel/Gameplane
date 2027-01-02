//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

// archiveTwoVolumeTemplate turns tmpl into a busybox template with a second
// data volume at /world, run as the archive worker's user like the
// multi-volume recovery test (kind's hostPath provisioner applies no fsGroup).
func archiveTwoVolumeTemplate(t *testing.T, tmpl string) {
	t.Helper()
	applyBusyboxTemplate(t, tmpl)
	patch := map[string]any{"spec": map[string]any{
		"security": map[string]any{"runAsUser": int64(65532), "runAsGroup": int64(65532), "fsGroup": int64(65532)},
		"storage": map[string]any{"size": "1Gi", "mountPath": "/data", "extra": []any{
			map[string]any{"name": "world", "mountPath": "/world", "size": "1Gi", "backupRole": "data"},
		}},
	}}
	data, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envInstance.Dyn.Resource(gameTemplateGVR).Patch(t.Context(), tmpl, types.MergePatchType, data, metav1.PatchOptions{}); err != nil {
		t.Fatalf("patch template %s: %v", tmpl, err)
	}
}

// archiveExec runs a shell script in the server's game container.
func archiveExec(t *testing.T, ns, gs, script string) {
	t.Helper()
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+gs+"-0", "sh", "-c", "set -eu; "+script); err != nil {
		t.Fatalf("exec in %s: %v\n%s", gs, err, out)
	}
}

// archiveAllDataBackup takes a restic backup of every data volume of gs.
func archiveAllDataBackup(t *testing.T, ns, gs, name string) {
	t.Helper()
	ctx := t.Context()
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1", "kind": "Backup",
		"metadata": map[string]any{"name": name, "namespace": ns},
		"spec": map[string]any{
			"serverRef": map[string]any{"name": gs}, "repoRef": map[string]any{"name": "e2e-restic-creds", "key": "repo"},
			"strategy": "restic-snapshot", "quiesce": false, "volumePolicy": "all-data",
		},
	}}
	backups := envInstance.Dyn.Resource(backupGVR).Namespace(ns)
	created, err := backups.Create(ctx, obj, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create backup %s: %v", name, err)
	}
	cleanupCreatedCR(ctx, t, backups, name, created.GetUID())
	if id := waitBackupSucceeded(t, ns, name, 6*time.Minute); id == "" {
		t.Fatalf("backup %s succeeded without a snapshot id", name)
	}
}

// archiveWatchReplacement starts a Pod on the copy Pod's node that reads the
// staging claim and waits until the copy worker's journal marks a target
// volume as being replaced, so the test stops the copy only after it changed
// data. It returns once that is seen; the Pod is removed when the test ends.
func archiveWatchReplacement(t *testing.T, ns, restore string) {
	t.Helper()
	pods := envInstance.K8s.CoreV1().Pods(ns)
	var node string
	envInstance.Eventually(t, 5*time.Minute, func() (bool, string) {
		pod, err := pods.Get(t.Context(), restore+"-copy", metav1.GetOptions{})
		if err != nil {
			return false, "get copy pod: " + err.Error()
		}
		node = pod.Spec.NodeName
		return node != "", "copy pod not scheduled"
	})
	uid, no, yes := int64(65532), false, true
	watch := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: restore + "-watch", Namespace: ns},
		Spec: corev1.PodSpec{
			NodeName:      node,
			RestartPolicy: corev1.RestartPolicyNever,
			SecurityContext: &corev1.PodSecurityContext{
				RunAsUser: &uid, RunAsGroup: &uid, RunAsNonRoot: &yes,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			Containers: []corev1.Container{{
				Name: "watch", Image: "busybox:1.36",
				Command: []string{"sh", "-c", `until grep -q '"Replac' /staging/safety/journal.json 2>/dev/null; do sleep 0.1; done; echo REPLACING; sleep 600`},
				SecurityContext: &corev1.SecurityContext{
					AllowPrivilegeEscalation: &no,
					Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
				},
				VolumeMounts: []corev1.VolumeMount{{Name: "staging", MountPath: "/staging", ReadOnly: true}},
			}},
			Volumes: []corev1.Volume{{Name: "staging", VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: restore + "-staging", ReadOnly: true},
			}}},
		},
	}
	if _, err := pods.Create(t.Context(), watch, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create watch pod: %v", err)
	}
	stop := func() {
		zero := int64(0)
		_ = pods.Delete(context.Background(), watch.Name, metav1.DeleteOptions{GracePeriodSeconds: &zero})
	}
	t.Cleanup(stop)
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		out, err := pods.GetLogs(watch.Name, &corev1.PodLogOptions{}).DoRaw(t.Context())
		if err != nil {
			return false, "watch logs: " + err.Error()
		}
		return strings.Contains(string(out), "REPLACING"), "waiting for a volume to be replaced"
	})
	// The staging claim must be free again for the operator's clean-up.
	stop()
}

// TestBackupArchives_UploadRestoreRollsBack (spec 048) stops the copy of an
// upload restore onto a two-volume server partway: the copy Pod is deleted
// once its journal marks a target volume as being replaced. Both volumes must
// hold their old data afterwards, at least one volume is reported put back,
// the server stays stopped and no staging claim is left.
func TestBackupArchives_UploadRestoreRollsBack(t *testing.T) {
	t.Parallel()
	const ns = "gameplane-games"
	suffix := time.Now().UnixNano()
	tmpl := fmt.Sprintf("e2e-archive-rb-tmpl-%d", suffix)
	src := fmt.Sprintf("e2e-archive-rb-src-%d", suffix)
	dst := fmt.Sprintf("e2e-archive-rb-dst-%d", suffix)
	bk := fmt.Sprintf("e2e-archive-rb-bk-%d", suffix)

	ensureResticRepo(t)
	archiveTwoVolumeTemplate(t, tmpl)
	archiveNewServer(t, ns, src, tmpl)
	archiveNewServer(t, ns, dst, tmpl)

	// Large new data keeps the copy running long enough to be stopped.
	archiveExec(t, ns, src, "echo new-primary > /data/marker; echo new-world > /world/marker; "+
		"head -c 100663296 /dev/urandom > /data/blob.bin; head -c 100663296 /dev/urandom > /world/blob.bin; sync")
	archiveExec(t, ns, dst, "echo old-primary > /data/marker; echo old-world > /world/marker; sync")
	archiveAllDataBackup(t, ns, src, bk)

	envInstance.BootstrapAdmin(t, adminUsername, adminPassword)
	admin := envInstance.APIClient(t, adminUsername, adminPassword)
	defer admin.Close()
	resp, archive := archiveDownload(t, admin, ns, bk, "tar.gz")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download source archive: %d %s", resp.StatusCode, archive)
	}

	name, status, body := archiveUploadBytes(t, admin, ns, dst, "tar.gz", "", archive)
	if name == "" {
		t.Fatalf("upload refused: %d %s", status, body)
	}
	rs := archiveWaitRestorePhase(t, ns, name, "AwaitingConfirmation", 10*time.Minute)
	archiveConfirm(t, admin, ns, rs)

	restores := envInstance.Dyn.Resource(restoreGVR).Namespace(ns)
	envInstance.Eventually(t, 10*time.Minute, func() (bool, string) {
		obj, err := restores.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, "get restore: " + err.Error()
		}
		if phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase"); phase == "Succeeded" || phase == "Failed" {
			msg, _, _ := unstructured.NestedString(obj.Object, "status", "message")
			t.Fatalf("restore ended %s before its copy could be stopped: %s", phase, msg)
		}
		sc, _, _ := unstructured.NestedString(obj.Object, "status", "upload", "safetyCopy", "phase")
		return sc == "Taking", "safety copy phase=" + sc
	})
	archiveWatchReplacement(t, ns, name)
	zero := int64(0)
	if err := envInstance.K8s.CoreV1().Pods(ns).Delete(context.Background(), name+"-copy", metav1.DeleteOptions{GracePeriodSeconds: &zero}); err != nil {
		t.Fatalf("delete copy pod: %v", err)
	}

	var msg string
	envInstance.Eventually(t, 15*time.Minute, func() (bool, string) {
		obj, err := restores.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			return false, "get restore: " + err.Error()
		}
		phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
		msg, _, _ = unstructured.NestedString(obj.Object, "status", "message")
		if phase == "Succeeded" {
			t.Fatalf("restore succeeded after its copy Pod was deleted: %s", msg)
		}
		return phase == "Failed", "phase=" + phase + " " + msg
	})
	if !strings.Contains(msg, "put back as it was") {
		t.Fatalf("failure message = %q, want the old data put back", msg)
	}
	rsObj, err := restores.Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	vols, _, _ := unstructured.NestedSlice(rsObj.Object, "status", "upload", "safetyCopy", "volumes")
	restored := 0
	for _, v := range vols {
		if m, ok := v.(map[string]any); ok && m["state"] == "Restored" {
			restored++
		}
	}
	if restored == 0 {
		t.Fatalf("no volume reported put back: %v", vols)
	}
	gsObj, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Get(t.Context(), dst, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if suspend, _, _ := unstructured.NestedBool(gsObj.Object, "spec", "suspend"); !suspend {
		t.Fatal("server was resumed after a failed copy")
	}
	archiveNoStagingClaims(t, ns, dst)

	if _, err := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns).Patch(t.Context(), dst, types.MergePatchType,
		[]byte(`{"spec":{"suspend":false}}`), metav1.PatchOptions{}); err != nil {
		t.Fatalf("resume %s: %v", dst, err)
	}
	archiveWaitGameReady(t, ns, dst)
	for file, want := range map[string]string{"/data/marker": "old-primary", "/world/marker": "old-world"} {
		// kubectl adds a "Defaulted container" line, as in the other archive tests.
		if out, err := archiveReadFile(t, ns, dst, file); err != nil || !strings.Contains(out, want) || strings.Contains(out, "new-") {
			t.Errorf("%s = %q (%v), want %q", file, out, err, want)
		}
	}
	for _, file := range []string{"/data/blob.bin", "/world/blob.bin"} {
		if out, err := envInstance.KubectlExec(t, ns, "pod/"+dst+"-0", "sh", "-c", "test ! -e "+file); err != nil {
			t.Errorf("%s from the archive is on the server: %v %s", file, err, out)
		}
	}
}
