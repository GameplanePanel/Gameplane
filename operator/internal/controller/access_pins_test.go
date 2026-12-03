package controller

import (
	"testing"
	"time"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestRestoreSourceBoundToCaptureAndLiveIdentities(t *testing.T) {
	ctx := t.Context()
	gs := &gp.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "survival", Namespace: "games", UID: "source"}}
	reader := exportTestClient(t, gs)
	src := &gp.Backup{ObjectMeta: metav1.ObjectMeta{Name: "snapshot", Namespace: "games", UID: "backup"}, Spec: gp.BackupSpec{ServerRef: gp.LocalObjectRef{Name: "survival"}}}
	rs := &gp.Restore{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{accessBackupUID: "backup", accessSourceServerUID: "source"}}}
	check := func(want bool) {
		t.Helper()
		if err := verifyRestoreSource(ctx, reader, rs, src); (err == nil) != want {
			t.Fatalf("restore source %v: %v", rs.Annotations, err)
		}
	}
	check(true)
	rs.Annotations[accessSourceServerUID] = "recreated"
	check(false)
	rs.Annotations[accessSourceServerUID] = ""
	check(false)
	rs.Annotations[accessSourceServerUID] = "source"
	src.Status.CaptureManifest = &gp.BackupCaptureManifest{ServerUID: "replaced"}
	check(false)
	src.Status.CaptureManifest.ServerUID = "source"
	check(true)
	src.Spec.Origin = &gp.BackupOrigin{ServerUID: "other"}
	check(false)
	src.Spec.Origin.ServerUID = "source"
	src.Annotations = map[string]string{accessServerUID: "another"}
	check(false)
	delete(src.Annotations, accessServerUID)
	src.UID = "other-backup"
	check(false)
	rs.Annotations = nil
	check(true)
}

func TestScheduleRejectsNamesakeBeforeFiringOrPruning(t *testing.T) {
	ctx := t.Context()
	ref := gp.LocalObjectRef{Name: "target"}
	gs := &gp.GameServer{ObjectMeta: metav1.ObjectMeta{Name: ref.Name, Namespace: "games", UID: "replacement"}}
	sched := &gp.BackupSchedule{ObjectMeta: metav1.ObjectMeta{Name: "nightly", Namespace: gs.Namespace, UID: "schedule", Annotations: map[string]string{accessServerUID: "original", accessDestinationUID: "repo"}}, Spec: gp.BackupScheduleSpec{Schedule: "* * * * *", ServerRef: ref}}
	old := &gp.Backup{ObjectMeta: metav1.ObjectMeta{Name: "prior", Namespace: gs.Namespace, UID: "prior"}}
	c := fake.NewClientBuilder().WithScheme(scrapeScheme(t)).WithObjects(gs, sched, old).WithStatusSubresource(sched).Build()
	r := &BackupScheduleReconciler{Client: c}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(sched)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(sched), sched); err != nil {
		t.Fatal(err)
	}
	if condition := meta.FindStatusCondition(sched.Status.Conditions, conditionScheduleValid); condition == nil || condition.Reason != "TargetReplaced" || sched.Status.NextScheduleTime != nil {
		t.Fatalf("replacement status %+v", sched.Status)
	}
	var backups gp.BackupList
	if err := c.List(ctx, &backups); err != nil || len(backups.Items) != 1 || backups.Items[0].UID != "prior" {
		t.Fatalf("unexpected backup create or deletion: %+v, %v", backups.Items, err)
	}
	if err := r.fire(ctx, sched, time.Unix(1, 0), "replacement"); err == nil {
		t.Fatal("server changed between decision and create")
	}
	if err := r.fire(ctx, sched, time.Unix(2, 0), "original"); err != nil {
		t.Fatal(err)
	}
	if err := c.List(ctx, &backups); err != nil || len(backups.Items) != 2 {
		t.Fatalf("authorized fire: %v", err)
	}
	for _, b := range backups.Items {
		if b.Name != "prior" && (b.Annotations[accessServerUID] != "original" || b.Annotations[accessDestinationUID] != "repo" || b.Spec.Origin.ServerUID != "original") {
			t.Fatalf("child lost pins: %+v", b)
		}
	}
}
