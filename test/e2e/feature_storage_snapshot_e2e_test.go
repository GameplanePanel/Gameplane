//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// The names deploy/kind/csi-snapshots.sh installs.
const (
	featureStorageClass         = "csi-hostpath-sc"
	featureStorageSnapshotClass = "csi-hostpath-snapclass"
)

var (
	featureStorageSnapshotGVR = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"}
	featureStorageContentGVR  = schema.GroupVersionResource{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotcontents"}
)

// TestFeatureStorage_VolumeSnapshotBackup needs a cluster prepared with
// deploy/kind/csi-snapshots.sh: it captures a real CSI VolumeSnapshot and
// restores it into a second server. The subtests are one story, in order.
func TestFeatureStorage_VolumeSnapshotBackup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if _, err := envInstance.K8s.StorageV1().StorageClasses().Get(ctx, featureStorageClass, metav1.GetOptions{}); err != nil {
		t.Fatalf("StorageClass %s (run deploy/kind/csi-snapshots.sh first): %v", featureStorageClass, err)
	}

	suffix := time.Now().UnixNano()
	ns := "gameplane-games"
	query := "?namespace=" + ns
	tmpl := fmt.Sprintf("e2e-csi-tmpl-%d", suffix)
	source := fmt.Sprintf("e2e-csi-src-%d", suffix)
	restored := fmt.Sprintf("e2e-csi-new-%d", suffix)
	backup := fmt.Sprintf("e2e-csi-bk-%d", suffix)
	restore := fmt.Sprintf("e2e-csi-rs-%d", suffix)
	before := fmt.Sprintf("csi-marker-before-%d", suffix)
	after := fmt.Sprintf("csi-marker-after-%d", suffix)

	admin := featureAdmin(t)
	applyBusyboxTemplate(t, tmpl)
	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(ns)
	applyBusyboxResource(t, servers, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": source, "namespace": ns},
		"spec": map[string]any{
			"templateRef": map[string]any{"name": tmpl},
			"storage":     map[string]any{"size": "1Gi", "storageClassName": featureStorageClass},
		},
	}})
	sourcePod := featureStorageReadyPod(t, ns, source)
	featureStorageWriteMarker(t, ns, source, before)
	sourceClaim := featureStorageClaim(t, ns, source)

	parent := t
	var contentName string
	if !t.Run("captures a VolumeSnapshot instead of running restic", func(t *testing.T) {
		featureStorageCreate(t, parent, admin, "/backups"+query, backupGVR, ns, backup, "Backup", map[string]any{
			"serverRef":               map[string]any{"name": source},
			"strategy":                "volume-snapshot",
			"volumeSnapshotClassName": featureStorageSnapshotClass,
			"quiesce":                 false, // busybox has no game protocol to flush
		})
		if id := waitBackupSucceeded(t, ns, backup, 5*time.Minute); id != backup {
			t.Fatalf("status.snapshotID = %q, want the VolumeSnapshot name %q", id, backup)
		}
		snapshot, err := envInstance.Dyn.Resource(featureStorageSnapshotGVR).Namespace(ns).Get(t.Context(), backup, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get VolumeSnapshot: %v", err)
		}
		if ready, _, _ := unstructured.NestedBool(snapshot.Object, "status", "readyToUse"); !ready {
			t.Fatalf("VolumeSnapshot is not readyToUse: %v", snapshot.Object["status"])
		}
		claim, _, _ := unstructured.NestedString(snapshot.Object, "spec", "source", "persistentVolumeClaimName")
		class, _, _ := unstructured.NestedString(snapshot.Object, "spec", "volumeSnapshotClassName")
		if claim != source+"-data" || class != featureStorageSnapshotClass {
			t.Fatalf("VolumeSnapshot of claim %q with class %q, want %q with %q", claim, class, source+"-data", featureStorageSnapshotClass)
		}
		contentName, _, _ = unstructured.NestedString(snapshot.Object, "status", "boundVolumeSnapshotContentName")
		got, err := envInstance.Dyn.Resource(backupGVR).Namespace(ns).Get(t.Context(), backup, metav1.GetOptions{})
		if err != nil {
			t.Fatalf("get Backup: %v", err)
		}
		if recorded, _, _ := unstructured.NestedString(got.Object, "status", "volumeSnapshotContentName"); contentName == "" || recorded != contentName {
			t.Fatalf("status.volumeSnapshotContentName = %q, bound content = %q", recorded, contentName)
		}
		jobs, err := envInstance.K8s.BatchV1().Jobs(ns).List(t.Context(), metav1.ListOptions{})
		if err != nil {
			t.Fatalf("list jobs: %v", err)
		}
		for _, job := range jobs.Items {
			for _, owner := range job.OwnerReferences {
				if owner.Kind == "Backup" && owner.Name == backup {
					t.Fatalf("volume-snapshot Backup ran Job %s", job.Name)
				}
			}
		}
	}) {
		t.FailNow()
	}

	// A restore that wrongly reused or rewound the source would lose this.
	featureStorageWriteMarker(t, ns, source, after)

	if !t.Run("restores into a new GameServer", func(t *testing.T) {
		if _, err := servers.Get(t.Context(), restored, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("target server exists before the restore: %v", err)
		}
		featureStorageCreate(t, parent, admin, "/restores"+query, restoreGVR, ns, restore, "Restore", map[string]any{
			"backupRef": map[string]any{"name": backup},
			"serverRef": map[string]any{"name": restored},
		})
	}) {
		t.FailNow()
	}
	// The operator creates this server without an owner, so remove it here;
	// registered on the parent to outlive the subtests that read it.
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if err := servers.Delete(cleanup, restored, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			t.Errorf("delete restored server %s: %v", restored, err)
		}
	})

	if !t.Run("new server holds the snapshot data", func(t *testing.T) {
		waitRestoreSucceeded(t, ns, restore, 8*time.Minute)
		featureStorageReadyPod(t, ns, restored)
		claim := featureStorageClaim(t, ns, restored)
		if claim.UID == sourceClaim.UID || claim.Spec.VolumeName == sourceClaim.Spec.VolumeName {
			t.Fatalf("restored server shares the source volume %s", claim.Spec.VolumeName)
		}
		if ds := claim.Spec.DataSource; ds == nil || ds.Kind != "VolumeSnapshot" || ds.Name != backup {
			t.Fatalf("restored claim dataSource = %+v, want VolumeSnapshot %s", ds, backup)
		}
		if got := featureStorageReadMarker(t, ns, restored); !strings.Contains(got, before) || strings.Contains(got, after) {
			t.Fatalf("restored marker = %q, want %q", got, before)
		}
	}) {
		t.FailNow()
	}

	t.Run("original server is left untouched", func(t *testing.T) {
		if got := featureStorageReadyPod(t, ns, source); got != sourcePod {
			t.Errorf("source pod UID = %s, want %s (it was restarted)", got, sourcePod)
		}
		claim := featureStorageClaim(t, ns, source)
		if claim.UID != sourceClaim.UID || claim.Spec.VolumeName != sourceClaim.Spec.VolumeName {
			t.Errorf("source claim changed: %s/%s, want %s/%s", claim.UID, claim.Spec.VolumeName, sourceClaim.UID, sourceClaim.Spec.VolumeName)
		}
		if got := featureStorageReadMarker(t, ns, source); !strings.Contains(got, after) {
			t.Errorf("source marker = %q, want %q", got, after)
		}
	})

	t.Run("refuses to restore over the original server", func(t *testing.T) {
		rejected := restore + "-over"
		createRestore(t, ns, rejected, source, backup)
		envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
			got, err := envInstance.Dyn.Resource(restoreGVR).Namespace(ns).Get(t.Context(), rejected, metav1.GetOptions{})
			if err != nil {
				return false, err.Error()
			}
			phase, _, _ := unstructured.NestedString(got.Object, "status", "phase")
			message, _, _ := unstructured.NestedString(got.Object, "status", "message")
			return phase == "Failed" && strings.Contains(message, "volume-snapshot restores create a new server"),
				"phase=" + phase + " message=" + message
		})
		if got := featureStorageReadyPod(t, ns, source); got != sourcePod {
			t.Errorf("source pod UID = %s, want %s (it was restarted)", got, sourcePod)
		}
		if got := featureStorageReadMarker(t, ns, source); !strings.Contains(got, after) {
			t.Errorf("source marker = %q, want %q", got, after)
		}
	})

	t.Run("deleting the Backup removes the VolumeSnapshot", func(t *testing.T) {
		resp, body, err := admin.Delete("/backups/" + backup + query)
		if err != nil || resp.StatusCode != http.StatusNoContent {
			t.Fatalf("delete backup: resp=%v err=%v body=%s", resp, err, body)
		}
		envInstance.Eventually(t, 3*time.Minute, func() (bool, string) {
			_, err := envInstance.Dyn.Resource(featureStorageSnapshotGVR).Namespace(ns).Get(t.Context(), backup, metav1.GetOptions{})
			if !apierrors.IsNotFound(err) {
				return false, fmt.Sprintf("VolumeSnapshot still there: %v", err)
			}
			// The class deletes on release, so the storage goes with it.
			_, err = envInstance.Dyn.Resource(featureStorageContentGVR).Get(t.Context(), contentName, metav1.GetOptions{})
			return apierrors.IsNotFound(err), fmt.Sprintf("VolumeSnapshotContent %s still there: %v", contentName, err)
		})
	})
}

// featureStorageCreate posts a gameplane object through the panel API and
// removes exactly that object when owner, the longer-lived test, ends.
func featureStorageCreate(t, owner *testing.T, admin *APIClient, path string, gvr schema.GroupVersionResource, ns, name, kind string, spec map[string]any) {
	t.Helper()
	resp, body, err := admin.Post(path, map[string]any{
		"apiVersion": "gameplane.local/v1alpha1",
		"kind":       kind,
		"metadata":   map[string]any{"name": name},
		"spec":       spec,
	})
	if err != nil || resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s: resp=%v err=%v body=%s", path, resp, err, body)
	}
	resources := envInstance.Dyn.Resource(gvr).Namespace(ns)
	created, err := resources.Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get created %s %s: %v", kind, name, err)
	}
	cleanupCreatedCR(owner.Context(), owner, resources, name, created.GetUID())
}

// featureStorageReadyPod waits for the server's game container and returns the
// pod's UID, which changes if the server is ever restarted.
func featureStorageReadyPod(t *testing.T, ns, server string) types.UID {
	t.Helper()
	var uid types.UID
	envInstance.Eventually(t, 4*time.Minute, func() (bool, string) {
		pod, err := envInstance.K8s.CoreV1().Pods(ns).Get(t.Context(), server+"-0", metav1.GetOptions{})
		if err != nil {
			return false, err.Error()
		}
		for _, status := range pod.Status.ContainerStatuses {
			if status.Name == "game" && status.Ready {
				uid = pod.UID
				return true, ""
			}
		}
		return false, "game container of " + server + " not ready"
	})
	return uid
}

func featureStorageClaim(t *testing.T, ns, server string) *corev1.PersistentVolumeClaim {
	t.Helper()
	claim, err := envInstance.K8s.CoreV1().PersistentVolumeClaims(ns).Get(t.Context(), server+"-data", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get claim of %s: %v", server, err)
	}
	if claim.Status.Phase != corev1.ClaimBound || claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != featureStorageClass {
		t.Fatalf("claim of %s is %s on class %v, want Bound on %s", server, claim.Status.Phase, claim.Spec.StorageClassName, featureStorageClass)
	}
	return claim
}

// featureStorageWriteMarker syncs so that a snapshot taken next holds the bytes.
func featureStorageWriteMarker(t *testing.T, ns, server, marker string) {
	t.Helper()
	if out, err := envInstance.KubectlExec(t, ns, "pod/"+server+"-0",
		"sh", "-c", `printf %s "$1" > /data/marker.txt && sync`, "sh", marker); err != nil {
		t.Fatalf("write marker on %s: %v\n%s", server, err, out)
	}
}

func featureStorageReadMarker(t *testing.T, ns, server string) string {
	t.Helper()
	// The pod of a restored server may be replaced once after it first starts.
	var out string
	envInstance.Eventually(t, 2*time.Minute, func() (bool, string) {
		var err error
		out, err = envInstance.KubectlExec(t, ns, "pod/"+server+"-0", "cat", "/data/marker.txt")
		return err == nil, fmt.Sprintf("read marker on %s: %v\n%s", server, err, out)
	})
	return out
}
