package controller

import (
	"context"
	"errors"
	"testing"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestSnapshotRestoreUsesNewAdmissionAndStartsWithCaptureOff(t *testing.T) {
	for _, state := range []string{"valid", "no policy", "missing approval", "changed destination", "repository as environment", "extra approval", "invalid source", "missing snapshot UID", "replaced snapshot", "changed backup", "missing creator", "invalid creator"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			scheme := scrapeScheme(t)
			if err := snapshotv1.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			gs := inlineServer()
			gs.Annotations[accessDestinationUID] = "old-source-pin"
			gs.Annotations["gameplane.local/owner-id"] = "889"
			gs.Annotations["gameplane.local/owner"] = "source-owner"
			gs.Annotations["gameplane.local/collaborators"] = "[123]"
			gs.Generation = 3
			gs.Spec.TemplateRef.Name = "game"
			ttl := int32(480)
			gs.Spec.Capture = &gp.CaptureConfiguration{Enabled: true, NodeDiagnostic: true, RetentionSeconds: &ttl}
			tmpl := &gp.GameTemplate{ObjectMeta: metav1.ObjectMeta{Name: "game", UID: "tmpl-uid", Generation: 2}}
			secret := scheduledDestination()
			backup := &gp.Backup{
				ObjectMeta: metav1.ObjectMeta{Name: "source", Namespace: provNS, UID: "backup-uid"},
				Spec:       gp.BackupSpec{ServerRef: gp.LocalObjectRef{Name: gs.Name}, Strategy: "volume-snapshot"},
				Status:     gp.BackupStatus{Phase: gp.BackupPhaseSucceeded, SnapshotID: "snapshot", VolumeSnapshotContentName: "content"},
			}
			snapshot := &snapshotv1.VolumeSnapshot{
				ObjectMeta: metav1.ObjectMeta{Name: "snapshot", Namespace: provNS, UID: "snapshot-uid",
					OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(backup, gp.GroupVersion.WithKind("Backup"))}},
				Status: &snapshotv1.VolumeSnapshotStatus{ReadyToUse: ptrTo(true), BoundVolumeSnapshotContentName: ptrTo("content")},
			}
			rs := &gp.Restore{
				ObjectMeta: metav1.ObjectMeta{Name: "new-restore", Namespace: provNS, UID: "restore-id", Annotations: map[string]string{
					accessSnapshotUID: "snapshot-uid", accessBackupUID: "backup-uid", accessSourceServerUID: string(gs.UID), accessSourceGeneration: "3", accessTemplateRevision: "",
					accessTemplateUID: "tmpl-uid", accessTemplateGeneration: "2", accessDestinationUID: "dest-uid",
					accessCreatorID: "145", accessCreatorName: "restorer",
				}},
				Spec:   gp.RestoreSpec{ServerRef: gp.LocalObjectRef{Name: "new"}, BackupRef: &gp.LocalObjectRef{Name: backup.Name}},
				Status: gp.RestoreStatus{SnapshotID: "snapshot", Phase: gp.RestorePhaseRunning},
			}
			switch state {
			case "missing snapshot UID":
				delete(rs.Annotations, accessSnapshotUID)
			case "replaced snapshot":
				snapshot.UID = "new"
			case "changed backup":
				rs.Annotations[accessBackupUID] = "old"
			case "missing creator":
				delete(rs.Annotations, accessCreatorID)
			case "invalid creator":
				rs.Annotations[accessCreatorID] = "0"
			case "no policy":
				gs.Spec.BackupPolicy = nil
				delete(rs.Annotations, accessDestinationUID)
			case "missing approval":
				delete(rs.Annotations, accessDestinationUID)
			case "changed destination":
				secret.UID = "other"
			case "extra approval":
				gs.Spec.BackupPolicy = nil
			case "invalid source":
				rs.Annotations[accessSourceGeneration] = "1"
			case "repository as environment":
				secret.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}
				gs.Spec.Env = []corev1.EnvVar{{Name: "DATA", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secret.Name}, Key: "password",
				}}}}
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, tmpl, backup, rs, secret, snapshot).WithStatusSubresource(rs, gs, backup).
				WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
					if server, ok := obj.(*gp.GameServer); ok {
						server.UID = "fresh-server-uid"
					}
					return cl.Create(ctx, obj, opts...)
				}}).Build()
			r := RestoreReconciler{Client: cl, APIReader: cl, Scheme: scheme}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(rs), rs); err != nil {
				t.Fatal(err)
			}
			if _, err := r.reconcileVolumeSnapshotRestore(ctx, rs, backup); err != nil {
				t.Fatal(err)
			}
			var got gp.GameServer
			err := cl.Get(ctx, client.ObjectKey{Namespace: provNS, Name: "new"}, &got)
			if state != "valid" && state != "no policy" {
				if !apierrors.IsNotFound(err) || rs.Status.Phase != gp.RestorePhaseFailed {
					t.Fatalf("unreviewed target created or restore not failed: %v, %+v", err, rs.Status)
				}
				return
			}
			if err != nil {
				t.Fatalf("target missing: %v status=%+v", err, rs.Status)
			}
			capture := got.Spec.Capture
			if got.Annotations["gameplane.local/owner-id"] != "145" || got.Annotations["gameplane.local/owner"] != "restorer" ||
				got.Annotations["gameplane.local/collaborators"] != "" || got.Annotations[accessSourceServerUID] != "" ||
				got.Annotations[accessCreatorID] != "" || got.Annotations[accessCreatorName] != "" {
				t.Fatalf("snapshot ownership did not start with its creator: %+v", got.Annotations)
			}
			if got.Annotations[accessSnapshotUID] != string(snapshot.UID) || got.Annotations[accessBackupUID] != string(backup.UID) {
				t.Fatalf("restored server lost snapshot identity: %v", got.Annotations)
			}
			if capture == nil || capture.Enabled || capture.NodeDiagnostic || capture.RetentionSeconds == nil || *capture.RetentionSeconds != ttl {
				t.Fatalf("incorrect capture settings: %+v", capture)
			}
			if got.Annotations[accessDestinationUID] != rs.Annotations[accessDestinationUID] {
				t.Fatalf("destination from source: %v", got.Annotations)
			}
			if state == "valid" && (got.Spec.BackupPolicy == nil || got.Spec.BackupPolicy.RepoRef.Name != secret.Name) {
				t.Fatal("reviewed destination was copied or lost")
			}
			var credentials corev1.SecretList
			if err := cl.List(ctx, &credentials); err != nil || len(credentials.Items) != 1 {
				t.Fatalf("unexpected credential copy: %d, err=%v", len(credentials.Items), err)
			}
			if err := r.ensureRestoredRefsFromSpec(ctx, &got); err != nil {
				t.Fatalf("resume rejected approved server: %v", err)
			}
			if state == "valid" {
				if err := cl.Get(ctx, client.ObjectKeyFromObject(secret), secret); err != nil {
					t.Fatal(err)
				}
				delete(secret.Labels, backupDestinationLabel)
				if err := cl.Update(ctx, secret); err != nil {
					t.Fatal(err)
				}
				if err := r.ensureRestoredRefsFromSpec(ctx, &got); !errors.Is(err, errRefNotOwned) {
					t.Fatalf("accepted retired destination: %v", err)
				}
			}
		})
	}
}

func TestRestoreReferenceCopyUsesLiveSource(t *testing.T) {
	ctx := t.Context()
	gs := provServerObj("source")
	target := provServerObj("target")
	target.Name = "new"
	scheme := scrapeScheme(t)
	secret := scheduledDestination()
	secret.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}
	stale := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	secret.OwnerReferences = nil
	secret.UID = "different"
	direct := fake.NewClientBuilder().WithScheme(scheme).WithObjects(secret).Build()
	r := RestoreReconciler{Client: stale, APIReader: direct, Scheme: scheme}
	plan := []refCopy{{Kind: secretRefKind, OrigName: secret.Name, CopyName: "copied"}}
	if err := r.ensureOwnedRefCopies(ctx, gs, target, plan); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("copied stale secret: %v", err)
	}
	if err := stale.Get(ctx, client.ObjectKey{Namespace: provNS, Name: "copied"}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("unexpected copy: %v", err)
	}
}

func TestSnapshotPlanTiedToRestoredReferences(t *testing.T) {
	const src = "game-env"
	ctx := t.Context()
	target := provServerObj("target")
	dst := restoredRefName(target.Name, src)
	target.Spec.Env = []corev1.EnvVar{{Name: "VAR", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: dst}, Key: "token",
	}}}}
	r := &RestoreReconciler{}
	rs := &gp.Restore{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{accessSourceServerUID: "source", accessBackupUID: "backup", accessSnapshotUID: "snapshot"}}}
	target.Annotations = map[string]string{accessSnapshotUID: "snapshot", accessBackupUID: "backup"}
	for _, plan := range []string{"", "{", "null", "[]", `[{"kind":"ConfigMap","origName":"game-env","copyName":"` + dst + `"}]`,
		`[{"kind":"Secret","origName":"foreign","copyName":"` + dst + `"}]`,
		`[{"kind":"Secret","origName":"game-env","copyName":"other"}]`} {
		rs.Annotations["restore.gameplane.local/copy-plan"] = plan
		if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
			t.Fatalf("unsafe plan %s: %v", plan, err)
		}
	}
	rs.Annotations["restore.gameplane.local/copy-plan"] = `[{"kind":"Secret","origName":"game-env","copyName":"` + dst + `"}]`
	if err := r.checkSnapshotPlan(ctx, rs, target); err != nil {
		t.Fatal(err)
	}
	target.Annotations[accessSnapshotUID] = "changed"
	if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("accepted changed snapshot: %v", err)
	}
	target.Annotations[accessSnapshotUID] = "snapshot"
	rs.Annotations[accessDestinationUID] = "added"
	if err := r.checkSnapshotPlan(ctx, rs, target); !errors.Is(err, errRefNotOwned) {
		t.Fatalf("unexpected added destination: %v", err)
	}
}

func TestSnapshotCopyRewritesEachOriginalNameOnce(t *testing.T) {
	env := func(name string) corev1.EnvVar {
		return corev1.EnvVar{ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}
	}
	spec := gp.GameServerSpec{Env: []corev1.EnvVar{env("first"), env("second"), env("first")}}
	rewriteRefs(&spec, []refCopy{
		{Kind: secretRefKind, OrigName: "first", CopyName: "second"}, {Kind: secretRefKind, OrigName: "second", CopyName: "third"},
	})
	for i, want := range []string{"second", "third", "second"} {
		if got := spec.Env[i].ValueFrom.SecretKeyRef.Name; got != want {
			t.Fatalf("rewrote element %d as %q, want %q", i, got, want)
		}
	}
}
