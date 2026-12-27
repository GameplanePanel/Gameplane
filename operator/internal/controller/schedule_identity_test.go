package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func inlineServer() *gp.GameServer {
	gs := provServerObj("server-uid")
	gs.Annotations = map[string]string{accessDestinationUID: "dest-uid"}
	gs.Spec.BackupPolicy = &gp.InlineBackupPolicy{
		Schedule: "*/5 * * * *", RepoRef: gp.SecretKeySelector{Name: "repo", Key: "repo"},
		PowerPolicy: "preserve", VolumePolicy: "primary-only", Retention: &gp.BackupRetention{KeepLast: 2},
	}
	return gs
}

func TestInlineScheduleRefusesCollisions(t *testing.T) {
	ctx := t.Context()
	gs := inlineServer()
	scheme := scrapeScheme(t)
	for name, change := range map[string]func(*gp.BackupSchedule){
		"independent":      func(b *gp.BackupSchedule) { b.OwnerReferences = nil },
		"predecessor":      func(b *gp.BackupSchedule) { b.OwnerReferences[0].UID = "foreign" },
		"wrong type":       func(b *gp.BackupSchedule) { b.OwnerReferences[0].Kind = "Backup" },
		"wrong API":        func(b *gp.BackupSchedule) { b.OwnerReferences[0].APIVersion = "other/v1" },
		"wrong owner name": func(b *gp.BackupSchedule) { b.OwnerReferences[0].Name = "other" },
		"conflicting pin":  func(b *gp.BackupSchedule) { b.Annotations = map[string]string{accessServerUID: "foreign"} },
		"shared": func(b *gp.BackupSchedule) {
			b.OwnerReferences = append(b.OwnerReferences, metav1.OwnerReference{UID: "second", Name: "another"})
		},
		"passive reference": func(b *gp.BackupSchedule) { b.OwnerReferences[0].Controller = nil },
		"deleting": func(b *gp.BackupSchedule) {
			at := metav1.Now()
			b.DeletionTimestamp = &at
			b.Finalizers = []string{"test.gameplane.local/wait"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := provScheduleObj("schedule", gs.UID, "unrelated", 7)
			change(b)
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(b).Build()
			r := GameServerReconciler{Client: cl, Scheme: scheme}
			if err := r.reconcileBackupSchedule(ctx, gs); err == nil {
				t.Fatal("adopted an unverified schedule")
			}
			var got gp.BackupSchedule
			if err := cl.Get(ctx, client.ObjectKeyFromObject(b), &got); err != nil || got.Spec.RepoRef.Name != "unrelated" || got.Spec.Retention.KeepLast != 7 {
				t.Fatalf("changed unrelated schedule %#v, err=%v", got.Spec, err)
			}
		})
	}
}

func TestBackupScheduleParserMatchesBothAdmittedDialects(t *testing.T) {
	for _, expression := range []string{"0 4 * * *", "45 0 3 * * MON", "*/5 9-17 * * 1-5"} {
		if _, err := parseBackupCron(expression); err != nil {
			t.Errorf("valid %q: %v", expression, err)
		}
	}
	for _, expression := range []string{"TZ=UTC\t0\t4\t*\t*\t*", "CRON_TZ=UTC 0 4 * * *", "0 25 * * *", "60 0 1 * * *", "*/0 * * * *"} {
		if _, err := parseBackupCron(expression); err == nil {
			t.Errorf("invalid schedule accepted: %q", expression)
		}
	}
}

func TestInlineScheduleMatchesOnlyTheCurrentPolicy(t *testing.T) {
	ctx := t.Context()
	gs := inlineServer()
	scheme := scrapeScheme(t)
	previous := provScheduleObj("schedule", gs.UID, "old", 10)
	previous.Annotations = map[string]string{accessServerUID: string(gs.UID), accessDestinationUID: "old", "custom": "retained"}
	previous.Spec.ConcurrencyPolicy = "Replace"
	deadline := int64(15)
	previous.Spec.StartingDeadlineSeconds = &deadline
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(previous, gs).Build()
	r := GameServerReconciler{Client: cl, Scheme: scheme}
	if err := r.reconcileBackupSchedule(ctx, gs); err != nil {
		t.Fatal(err)
	}
	var got gp.BackupSchedule
	if err := cl.Get(ctx, client.ObjectKeyFromObject(previous), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[accessDestinationUID] != "dest-uid" || got.Annotations[accessServerUID] != string(gs.UID) || got.Annotations["custom"] != "retained" ||
		got.Spec.ConcurrencyPolicy != "Forbid" || got.Spec.Strategy != "restic-snapshot" || !got.Spec.Quiesce || got.Spec.StartingDeadlineSeconds != nil ||
		got.Spec.RepoRef.Name != "repo" || got.Spec.Retention.KeepLast != 2 {
		t.Fatalf("inline schedule inherited stale settings: %+v", got)
	}
	scheduler := BackupScheduleReconciler{Client: cl}
	if uid, err := scheduler.liveServerUID(ctx, &got); err != nil || uid != gs.UID {
		t.Fatalf("valid policy rejected: uid=%q err=%v", uid, err)
	}
	for _, change := range []func(*gp.BackupSchedule){
		func(b *gp.BackupSchedule) { b.Spec.ConcurrencyPolicy = "Replace" },
		func(b *gp.BackupSchedule) { b.Annotations[accessDestinationUID] = "old" },
		func(b *gp.BackupSchedule) { delete(b.Annotations, accessDestinationUID) },
		func(b *gp.BackupSchedule) { b.Spec.Suspend = true },
		func(b *gp.BackupSchedule) { b.OwnerReferences[0].Controller = nil },
		func(b *gp.BackupSchedule) {
			b.OwnerReferences = append(b.OwnerReferences, metav1.OwnerReference{UID: "second", Name: "another"})
		},
		func(b *gp.BackupSchedule) { b.OwnerReferences[0].Name = "other" },
	} {
		stale := got.DeepCopy()
		change(stale)
		if uid, err := scheduler.liveServerUID(ctx, stale); err != nil || uid != "" {
			t.Fatalf("stale policy still executable: %q %v", uid, err)
		}
	}
	if err := cl.Get(ctx, client.ObjectKeyFromObject(gs), gs); err != nil {
		t.Fatal(err)
	}
	gs.Spec.BackupPolicy = nil
	if err := cl.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	if uid, err := scheduler.liveServerUID(ctx, &got); err != nil || uid != "" {
		t.Fatalf("removed policy still executable: %q %v", uid, err)
	}
}

func scheduledDestination() *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name: "repo", Namespace: provNS, UID: "dest-uid", Labels: map[string]string{backupDestinationLabel: "true"},
	}, Data: map[string][]byte{"repo": []byte("s3:example.test/bucket"), "password": []byte("test-password")}}
}

func TestScheduleRechecksDestinationBeforeReplaceAndRetention(t *testing.T) {
	for _, state := range []string{"missing", "renamed", "unlabelled", "retiring", "partial", "ssh", "missing pin", "empty pin", "valid", "CSI"} {
		t.Run(state, func(t *testing.T) {
			gs := provServerObj("server-uid")
			b := provScheduleObj("schedule", gs.UID, "repo", 1)
			b.OwnerReferences = nil // independent schedule
			b.Spec.Schedule = "* * * * *"
			b.CreationTimestamp = metav1.NewTime(time.Now().Add(-time.Hour))
			b.Spec.ConcurrencyPolicy = "Replace"
			b.Annotations = map[string]string{accessServerUID: string(gs.UID), accessDestinationUID: "dest-uid"}
			b.Status.Active = []corev1.ObjectReference{{Name: "stale"}}
			secret := scheduledDestination()
			active := provBackup("running", "schedule", "server-uid", "repo", "", gp.BackupPhaseRunning, 0)
			older := provBackup("older", "schedule", "server-uid", "repo", "id1", gp.BackupPhaseSucceeded, 2*time.Hour)
			newer := provBackup("newer", "schedule", "server-uid", "repo", "id2", gp.BackupPhaseSucceeded, time.Hour)
			foreign := provBackup("other", "schedule", "server-uid", "repo", "", gp.BackupPhaseRunning, 0)
			foreign.Spec.ServerRef.Name = "other"
			conflict := provBackup("conflict", "schedule", "server-uid", "repo", "", gp.BackupPhaseRunning, 0)
			conflict.Annotations = map[string]string{accessServerUID: "other-uid"}
			wrongManifest := provBackup("foreign", "schedule", "server-uid", "repo", "id3", gp.BackupPhaseSucceeded, time.Minute)
			wrongManifest.Status.CaptureManifest = &gp.BackupCaptureManifest{ServerUID: "other-uid"}
			objs := []client.Object{gs, b, active, older, newer, foreign, conflict, wrongManifest}
			switch state {
			case "renamed":
				secret.UID = "different"
			case "unlabelled":
				delete(secret.Labels, backupDestinationLabel)
			case "retiring":
				at := metav1.Now()
				secret.DeletionTimestamp = &at
				secret.Finalizers = []string{"test.gameplane.local/wait"}
			case "partial":
				delete(secret.Data, "password")
			case "ssh":
				secret.Data["repo"] = []byte("sftp:user@host:/backups")
			case "missing pin":
				delete(b.Annotations, accessDestinationUID)
			case "empty pin":
				b.Annotations[accessDestinationUID] = ""
			case "CSI":
				b.Spec.Strategy = "volume-snapshot"
				b.Spec.RepoRef = nil
				delete(b.Annotations, accessDestinationUID)
			}
			if state != "missing" && state != "CSI" {
				objs = append(objs, secret)
			}
			cl := provReconcile(t, objs...)
			var got gp.BackupSchedule
			if err := cl.Get(t.Context(), client.ObjectKeyFromObject(b), &got); err != nil {
				t.Fatal(err)
			}
			for _, untouched := range []*gp.Backup{newer, foreign, conflict, wrongManifest} {
				provIntact(t, cl, untouched)
			}
			var list gp.BackupList
			if err := cl.List(t.Context(), &list); err != nil {
				t.Fatal(err)
			}
			if state == "valid" || state == "CSI" {
				if !provDeleting(t, cl, active.Name) || !provDeleting(t, cl, older.Name) || len(list.Items) != 7 || got.Status.LastScheduleTime == nil {
					t.Fatalf("approved job did not fire, replace and trim: %+v", got.Status)
				}
				if len(got.Status.Active) != 1 || got.Status.Active[0].Name != active.Name {
					t.Fatalf("unrelated active backup surfaced: %v", got.Status.Active)
				}
				for _, child := range list.Items {
					if child.Spec.Origin != nil && child.Name != active.Name && child.Status.Phase == "" &&
						(child.Annotations[accessServerUID] != string(gs.UID) || child.Annotations[accessDestinationUID] != b.Annotations[accessDestinationUID]) {
						t.Fatalf("lost child identity: %v", child.Annotations)
					}
				}
				return
			}
			provIntact(t, cl, active)
			provIntact(t, cl, older)
			cond := meta.FindStatusCondition(got.Status.Conditions, conditionScheduleValid)
			if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "DestinationUnavailable" || got.Status.LastScheduleTime != nil ||
				got.Status.NextScheduleTime != nil || len(got.Status.Active) != 0 || len(list.Items) != 6 {
				t.Fatalf("unapproved schedule executed: %+v", got.Status)
			}
		})
	}
}

func TestScheduledDeletesPinTheObservedVersion(t *testing.T) {
	scheme := scrapeScheme(t)
	b := provBackup("pending", "schedule", "server-uid", "repo", "", gp.BackupPhaseRunning, 0)
	b.ResourceVersion = "27"
	deletes := 0
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(b).WithInterceptorFuncs(interceptor.Funcs{
		Delete: func(ctx context.Context, cl client.WithWatch, obj client.Object, options ...client.DeleteOption) error {
			deletes++
			p := (&client.DeleteOptions{}).ApplyOptions(options).Preconditions
			if p == nil || p.UID == nil || *p.UID != b.UID || p.ResourceVersion == nil || *p.ResourceVersion != "27" {
				t.Fatalf("missing deletion precondition: %+v", p)
			}
			return cl.Delete(ctx, obj, options...)
		},
	}).Build()
	pending := b.DeepCopy()
	pending.UID = ""
	if err := deleteScheduledBackup(t.Context(), cl, pending); err == nil || deletes != 0 {
		t.Fatalf("deleted without observing the backup UID: calls=%d, err=%v", deletes, err)
	}
	if err := deleteScheduledBackup(t.Context(), cl, b); err != nil || deletes != 1 {
		t.Fatalf("delete calls=%d: %v", deletes, err)
	}
}
