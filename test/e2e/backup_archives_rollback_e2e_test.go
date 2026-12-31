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

// TestBackupArchives_UploadRestoreRollsBack (spec 048) stops the copy of an
// upload restore onto a two-volume server partway: the copy Pod is deleted
// once the safety copy is taken. Wherever the worker stood, both volumes must
// hold their old data afterwards, the server stays stopped and no staging
// claim is left.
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
	if !strings.Contains(msg, "put back as it was") && !strings.Contains(msg, "before any volume") {
		t.Fatalf("failure message = %q, want the old data put back", msg)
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
