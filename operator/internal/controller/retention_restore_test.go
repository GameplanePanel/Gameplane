package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestRetentionReadsRestoresOnlyBeforeDeletion(t *testing.T) {
	for _, tc := range []struct {
		name         string
		keepLast     int32
		phase        gp.RestorePhase
		failList     bool
		wantLists    int
		deleteSource bool
	}{
		{name: "all kept", keepLast: 3, failList: true},
		{name: "pending", keepLast: 1, phase: gp.RestorePhasePending, wantLists: 1},
		{name: "running", keepLast: 1, phase: gp.RestorePhaseRunning, wantLists: 1},
		{name: "resuming", keepLast: 1, phase: gp.RestorePhaseResuming, wantLists: 1},
		{name: "finished", keepLast: 1, phase: gp.RestorePhaseSucceeded, wantLists: 1, deleteSource: true},
		{name: "failed", keepLast: 1, phase: gp.RestorePhaseFailed, wantLists: 1, deleteSource: true},
		{name: "lookup failed", keepLast: 1, failList: true, wantLists: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := scrapeScheme(t)
			sched := provScheduleObj("schedule", "server", "repo", tc.keepLast)
			server := provServerObj("server")
			newest := provBackup("newest", "schedule", "server", "repo", "new", gp.BackupPhaseSucceeded, time.Hour)
			middle := provBackup("middle", "schedule", "server", "repo", "mid", gp.BackupPhaseSucceeded, 2*time.Hour)
			source := provBackup("source", "schedule", "server", "repo", "old", gp.BackupPhaseSucceeded, 3*time.Hour)
			// The cache has not seen the Restore yet. Only the API reader
			// can protect its source when multiple backups are due for pruning.
			c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(server, newest, middle, source).Build()
			restore := &gp.Restore{
				ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: sched.Namespace},
				Spec:       gp.RestoreSpec{BackupRef: &gp.LocalObjectRef{Name: source.Name}},
				Status:     gp.RestoreStatus{Phase: tc.phase},
			}
			listErr := errors.New("restore lookup unavailable")
			lists := 0
			live := fake.NewClientBuilder().WithScheme(scheme).WithObjects(server, newest, middle, source, restore).
				WithInterceptorFuncs(interceptor.Funcs{
					List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						if _, ok := list.(*gp.RestoreList); ok {
							lists++
							if tc.failList {
								return listErr
							}
						}
						return c.List(ctx, list, opts...)
					},
				}).Build()
			r := &BackupScheduleReconciler{Client: c, APIReader: live, Scheme: scheme}
			err := r.trimBackups(t.Context(), sched)
			if tc.failList && tc.wantLists > 0 {
				if !errors.Is(err, listErr) {
					t.Fatalf("expected restore lookup failure, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if lists != tc.wantLists {
				t.Fatalf("live Restore LISTs = %d, want %d", lists, tc.wantLists)
			}
			provIntact(t, c, newest)
			if provDeleting(t, c, middle.Name) != (tc.keepLast == 1 && !tc.failList) {
				t.Fatal("wrong deletion decision for an unreferenced backup")
			}
			if provDeleting(t, c, source.Name) != tc.deleteSource {
				t.Fatal("wrong deletion decision for the restore source")
			}
		})
	}
}
