package controller

import (
	"errors"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// A Backup that cannot start must name the volume it waits for, both while it
// waits and once its preparation deadline has passed.
func TestBackupNamesMissingVolume(t *testing.T) {
	key := client.ObjectKey{Namespace: "ns", Name: "server-data"}
	for name, tc := range map[string]struct {
		change func(*testing.T, *BackupReconciler, *corev1.PersistentVolumeClaim)
		want   string
	}{
		"gone": {func(t *testing.T, r *BackupReconciler, claim *corev1.PersistentVolumeClaim) {
			if err := r.Delete(t.Context(), claim); err != nil {
				t.Fatal(err)
			}
		}, "game volume ns/server-data does not exist"},
		"without storage": {func(t *testing.T, r *BackupReconciler, claim *corev1.PersistentVolumeClaim) {
			claim.Spec.VolumeName = ""
			if err := r.Update(t.Context(), claim); err != nil {
				t.Fatal(err)
			}
			claim.Status.Phase = corev1.ClaimPending
			if err := r.Status().Update(t.Context(), claim); err != nil {
				t.Fatal(err)
			}
		}, "game volume ns/server-data has no storage yet"},
		"present": {func(*testing.T, *BackupReconciler, *corev1.PersistentVolumeClaim) {}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			backup := guardBackup("first")
			backup.Spec.Quiesce = false
			r, _ := guardFixture(t, backup)
			var pod corev1.Pod
			if err := r.Get(t.Context(), client.ObjectKey{Namespace: "ns", Name: "server-0"}, &pod); err != nil {
				t.Fatal(err)
			}
			if err := r.Delete(t.Context(), &pod); err != nil {
				t.Fatal(err)
			}
			var claim corev1.PersistentVolumeClaim
			if err := r.Get(t.Context(), key, &claim); err != nil {
				t.Fatal(err)
			}
			tc.change(t, r, &claim)

			guardPass(t, r, "first")
			b := guardGetBackup(t, r, "first")
			check := func(message string) {
				t.Helper()
				if !strings.Contains(message, tc.want) || (tc.want == "") == strings.Contains(message, "game volume") {
					t.Errorf("message %q, want %q in it", message, tc.want)
				}
			}
			waiting := meta.FindStatusCondition(b.Status.Conditions, "CaptureReady")
			if waiting == nil || waiting.Reason != "WorkerPreparing" {
				t.Fatalf("backup does not report that it waits: %+v", b.Status)
			}
			check(waiting.Message)

			b.Annotations[backupPreparationDeadlineAnnotation] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339Nano)
			// A backup that pauses saving can expire while it waits for the pod.
			_, err := r.waitForBackupSource(t.Context(), b, "source pod absent")
			if !errors.Is(err, errBackupSourceStartupTimeout) {
				t.Fatalf("expired wait returned %v", err)
			}
			check(err.Error())
			if err := r.Update(t.Context(), b); err != nil {
				t.Fatal(err)
			}
			guardPass(t, r, "first")
			b = guardGetBackup(t, r, "first")
			if b.Status.Phase != gameplanev1alpha1.BackupPhaseFailed {
				t.Fatalf("phase %s, want Failed", b.Status.Phase)
			}
			check(b.Status.Message)
		})
	}
}
