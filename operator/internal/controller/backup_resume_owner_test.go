package controller

import (
	"errors"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestBackupResumeUsesLiveOwnerAcrossRestart(t *testing.T) {
	for _, tc := range []string{"ordinary", "inconsistent metadata"} {
		t.Run(tc, func(t *testing.T) {
			r, q := guardFixture(t, guardBackup("copy"))
			guardPass(t, r, "copy")
			b := guardGetBackup(t, r, "copy")
			if q.quiesced != 1 || q.unquiesced != 0 {
				t.Fatalf("before completion: pause=%d resume=%d", q.quiesced, q.unquiesced)
			}
			if err := r.releaseBackupTarget(t.Context(), b); err == nil {
				t.Fatal("released a lifecycle owner that still owed resume")
			}
			if tc == "inconsistent metadata" {
				b.Annotations[annoUnquiescedAt] = "stale"
				b.Annotations[backupCleanupOutcomeAnnotation] = "source-gone"
				if err := r.Update(t.Context(), b); err != nil {
					t.Fatal(err)
				}
			}
			key := client.ObjectKeyFromObject(b)
			var job batchv1.Job
			if err := r.Get(t.Context(), key, &job); err != nil {
				t.Fatal(err)
			}
			job.Status.Succeeded = 1
			if err := r.Status().Update(t.Context(), &job); err != nil {
				t.Fatal(err)
			}
			q.unquiesceErr = errors.New("acknowledgment unavailable")
			guardPass(t, r, b.Name)
			owner := func() (lifecycleOperation, bool) {
				t.Helper()
				var gs gameplanev1alpha1.GameServer
				if err := r.Get(t.Context(), client.ObjectKey{Namespace: b.Namespace, Name: b.Spec.ServerRef.Name}, &gs); err != nil {
					t.Fatal(err)
				}
				op, held, err := lifecycleOwner(&gs)
				if err != nil {
					t.Fatal(err)
				}
				return op, held
			}
			firstAttempts := q.unquiesced
			b = guardGetBackup(t, r, b.Name)
			if !meta.IsStatusConditionFalse(b.Status.Conditions, "Unquiesced") || firstAttempts == 0 {
				t.Fatalf("missing acknowledgment: conditions=%v attempts=%d", b.Status.Conditions, firstAttempts)
			}
			if op, held := owner(); !held || op.UID != b.UID || !op.NeedsUnquiesce {
				t.Fatalf("missing acknowledgment lost owner: %+v", op)
			}
			if tc == "inconsistent metadata" {
				delete(b.Annotations, annoQuiesceAttempted)
				delete(b.Annotations, backupTargetAnnotation)
				delete(b.Annotations, backupPreparationAnnotation)
				if err := r.Update(t.Context(), b); err != nil {
					t.Fatal(err)
				}
			}
			q.unquiesceErr = nil
			r = &BackupReconciler{Client: r.Client, Scheme: r.Scheme, AgentClient: q, LogReader: r.LogReader}
			for range 2 {
				if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
					t.Fatal(err)
				}
			}
			b = guardGetBackup(t, r, b.Name)
			condition := meta.FindStatusCondition(b.Status.Conditions, "Unquiesced")
			if b.Status.Phase != gameplanev1alpha1.BackupPhaseSucceeded || condition == nil || condition.Status != metav1.ConditionTrue || condition.Reason != "Unquiesced" {
				t.Fatalf("completed backup: %+v", b.Status)
			}
			if _, held := owner(); held || q.quiesced != 1 || q.unquiesced != firstAttempts+1 {
				t.Fatalf("after recovery: owner held=%t pause=%d resume=%d", held, q.quiesced, q.unquiesced)
			}
		})
	}
}
