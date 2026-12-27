package controller

import (
	"errors"
	"strings"
	"testing"

	snapshotv1 "github.com/kubernetes-csi/external-snapshotter/client/v8/apis/volumesnapshot/v1"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func snapshotClaimFixture(gs *v1.GameServer, snapshot string) *corev1.PersistentVolumeClaim {
	group := "snapshot.storage.k8s.io"
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-data", Namespace: gs.Namespace, UID: "claim-uid",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, v1.GroupVersion.WithKind("GameServer"))}},
		Spec: corev1.PersistentVolumeClaimSpec{DataSource: &corev1.TypedLocalObjectReference{APIGroup: &group, Kind: "VolumeSnapshot", Name: snapshot}},
	}
}

func TestCompletedSnapshotRestoreAllowsReprovisionedOwnedClaim(t *testing.T) {
	gs := &v1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: "ns", UID: "server-uid",
		Annotations: map[string]string{annoRestoreCreatedBy: "old-restore"}}}
	claim := snapshotClaimFixture(gs, "old-snapshot")
	claim.Spec.DataSource = nil
	scheme := scrapeScheme(t)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(claim).Build()
	gr := &GameServerReconciler{Client: cl, Scheme: scheme}
	if err := gr.reconcilePVC(t.Context(), gs, &v1.GameTemplate{}); err != nil {
		t.Fatalf("completed Restore must permit normal operations on the owned PVC: %v", err)
	}
}

func TestLegacyCreatingRestoreGuardChecksPinnedSnapshot(t *testing.T) {
	target := &v1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: "ns", UID: "server-uid",
		Annotations: map[string]string{annoRestoreCreatedBy: "restore", restoreGuardAnnotation: restoreIdentityJSON("restore", "restore-uid")}},
		Spec: v1.GameServerSpec{Storage: &v1.GameStorageSpec{DataSource: &v1.GameDataSource{Kind: "VolumeSnapshot", Name: "world"}}}}
	for _, source := range []string{"world", "another-snapshot"} {
		t.Run(source, func(t *testing.T) {
			rs := &v1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: "ns", UID: "restore-uid"},
				Spec: v1.RestoreSpec{ServerRef: v1.LocalObjectRef{Name: target.Name}}, Status: v1.RestoreStatus{SnapshotID: source}}
			scheme := scrapeScheme(t)
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rs, snapshotClaimFixture(target, "world")).Build()
			gr := &GameServerReconciler{Client: cl, Scheme: scheme}
			err := gr.reconcilePVC(t.Context(), target, &v1.GameTemplate{})
			if source == "world" && err != nil || source != "world" && !errors.Is(err, errSnapshotClaimConflict) {
				t.Fatalf("legacy creating Restore pinned %s: %v", source, err)
			}
		})
	}
}

func TestSnapshotTargetProvisionsFreshClaimOnlyForActiveRestore(t *testing.T) {
	for _, state := range []string{"fresh", "snapshot missing", "restore missing", "restore failed", "target replaced", "claim disappeared", "source changed"} {
		t.Run(state, func(t *testing.T) {
			backup := guardBackup("world")
			backup.Spec.Strategy = "volume-snapshot"
			backup.Status.Phase = v1.BackupPhaseSucceeded
			backup.Status.SnapshotID = backup.Name
			r, _ := guardFixture(t, backup)
			snapshot := &snapshotv1.VolumeSnapshot{ObjectMeta: metav1.ObjectMeta{Name: backup.Name, Namespace: backup.Namespace,
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(backup, v1.GroupVersion.WithKind("Backup"))}},
				Status: &snapshotv1.VolumeSnapshotStatus{ReadyToUse: ownerBoolPtr(true)}}
			if state != "snapshot missing" {
				if err := r.Create(t.Context(), snapshot); err != nil {
					t.Fatal(err)
				}
			}
			gs := &v1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: backup.Namespace, UID: "target-uid",
				Annotations: map[string]string{annoRestoreCreatedBy: "restore", restoreSnapshotAnnotation: backup.Name}},
				Spec: v1.GameServerSpec{Storage: &v1.GameStorageSpec{DataSource: &v1.GameDataSource{Kind: "VolumeSnapshot", Name: backup.Name}}}}
			rs := &v1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: gs.Namespace, UID: "restore-uid",
				Annotations: map[string]string{restoreTargetAnnotation: restoreIdentityJSON(gs.Name, gs.UID)}},
				Spec: v1.RestoreSpec{ServerRef: v1.LocalObjectRef{Name: gs.Name}}, Status: v1.RestoreStatus{SnapshotID: backup.Name}}
			op := lifecycleOperation{lifecycleIdentity: restoreLifecycleIdentity(gs, rs)}
			op.InitialStartup = true
			gs.Annotations[lifecycleOperationAnnotation] = lifecycleOperationJSON(op)
			switch state {
			case "restore failed":
				rs.Status.Phase = v1.RestorePhaseFailed
			case "target replaced":
				rs.Annotations[restoreTargetAnnotation] = restoreIdentityJSON(gs.Name, "previous-target-uid")
			case "claim disappeared":
				rs.Annotations[restoreClaimAnnotation] = restoreIdentityJSON("target-data", "previous-claim-uid")
			case "source changed":
				gs.Spec.Storage.DataSource.Name = "different"
			}
			if state != "restore missing" {
				if err := r.Create(t.Context(), rs); err != nil {
					t.Fatal(err)
				}
			}
			gr := &GameServerReconciler{Client: r.Client, APIReader: r.Client, Scheme: r.Scheme}
			err := gr.reconcilePVC(t.Context(), gs, &v1.GameTemplate{})
			key := client.ObjectKey{Namespace: gs.Namespace, Name: "target-data"}
			var claim corev1.PersistentVolumeClaim
			readErr := r.Get(t.Context(), key, &claim)
			if state != "fresh" {
				if state == "snapshot missing" && !apierrors.IsNotFound(err) || state != "snapshot missing" && !errors.Is(err, errSnapshotClaimConflict) {
					t.Fatalf("unexpected provisioning error: %v", err)
				}
				if !apierrors.IsNotFound(readErr) {
					t.Fatalf("target PVC should still be absent: %v", readErr)
				}
				return
			}
			if err != nil || readErr != nil || !metav1.IsControlledBy(&claim, gs) ||
				claim.Spec.DataSource == nil || claim.Spec.DataSource.Name != backup.Name || claim.Spec.DataSource.Kind != "VolumeSnapshot" {
				t.Fatalf("expected a new, owned, snapshot-seeded claim; got %+v, reconcile error %v, read error %v", claim, err, readErr)
			}
			version := claim.ResourceVersion
			if err := gr.reconcilePVC(t.Context(), gs, &v1.GameTemplate{}); err != nil {
				t.Fatal(err)
			}
			if err := r.Get(t.Context(), key, &claim); err != nil || claim.ResourceVersion != version {
				t.Fatalf("retry changed the claim: %s -> %s, error %v", version, claim.ResourceVersion, err)
			}
		})
	}
}

func TestConflictingSnapshotClaimCleanupOnlyReconcilesStoppedWorkload(t *testing.T) {
	gs := filesStartTestServer()
	gs.UID = "target-uid"
	gs.Spec.Suspend = true
	gs.Spec.TemplateRef.Name = "template"
	gs.Status.Phase = v1.GameServerPhaseSuspended
	gs.Spec.Storage = &v1.GameStorageSpec{DataSource: &v1.GameDataSource{Kind: "VolumeSnapshot", Name: "world"}}
	gs.Annotations[annoRestoreCreatedBy] = "restore"
	gs.Annotations[restoreSnapshotAnnotation] = "world"
	gs.Annotations[restoreGuardAnnotation] = restoreIdentityJSON("restore", "restore-uid")
	claim := snapshotClaimFixture(gs, "world")
	claim.OwnerReferences = nil
	rs := &v1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: gs.Namespace, UID: "restore-uid"},
		Spec: v1.RestoreSpec{ServerRef: v1.LocalObjectRef{Name: gs.Name}}, Status: v1.RestoreStatus{SnapshotID: "world"}}
	r := lifecycleGameServerFixture(t, gs, claim, rs)
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(gs)}); err != nil {
		t.Fatal(err)
	}
	var ss appsv1.StatefulSet
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &ss); err != nil || ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 {
		t.Fatalf("missing stopped workload fence: replicas %v, error %v", ss.Spec.Replicas, err)
	}
	var pods corev1.PodList
	if err := r.List(t.Context(), &pods); err != nil || len(pods.Items) != 0 {
		t.Fatalf("unexpected cleanup pods: %v, %v", pods.Items, err)
	}
	var jobs batchv1.JobList
	if err := r.List(t.Context(), &jobs); err != nil || len(jobs.Items) != 0 {
		t.Fatalf("unexpected cleanup jobs: %v, %v", jobs.Items, err)
	}
}

func TestSnapshotTargetPVCReconciliationPreservesExistingClaim(t *testing.T) {
	target := &v1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: "ns", UID: "server-uid",
		Annotations: map[string]string{annoRestoreCreatedBy: "restore", restoreSnapshotAnnotation: "world"}},
		Spec: v1.GameServerSpec{Storage: &v1.GameStorageSpec{DataSource: &v1.GameDataSource{Kind: "VolumeSnapshot", Name: "world"}}}}
	for _, tc := range []struct {
		name   string
		change func(*corev1.PersistentVolumeClaim)
		ok     bool
	}{
		{"matching retry", func(*corev1.PersistentVolumeClaim) {}, true},
		{"unowned", func(p *corev1.PersistentVolumeClaim) { p.OwnerReferences = nil }, false},
		{"previous server", func(p *corev1.PersistentVolumeClaim) { p.OwnerReferences[0].UID = "previous" }, false},
		{"shared", func(p *corev1.PersistentVolumeClaim) {
			p.OwnerReferences = append(p.OwnerReferences, metav1.OwnerReference{UID: "other"})
		}, false},
		{"passive", func(p *corev1.PersistentVolumeClaim) { p.OwnerReferences[0].Controller = nil }, false},
		{"other snapshot", func(p *corev1.PersistentVolumeClaim) { p.Spec.DataSource.Name = "different" }, false},
		{"empty source", func(p *corev1.PersistentVolumeClaim) { p.Spec.DataSource = nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claim := snapshotClaimFixture(target, "world")
			tc.change(claim)
			scheme := scrapeScheme(t)
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(claim).Build()
			var before, after corev1.PersistentVolumeClaim
			key := client.ObjectKeyFromObject(claim)
			if err := cl.Get(t.Context(), key, &before); err != nil {
				t.Fatal(err)
			}
			r := &GameServerReconciler{Client: cl, APIReader: cl, Scheme: scheme}
			err := r.reconcilePVC(t.Context(), target, &v1.GameTemplate{})
			if (err == nil) != tc.ok {
				t.Fatalf("reconcile PVC: %v", err)
			}
			if err := cl.Get(t.Context(), key, &after); err != nil || after.ResourceVersion != before.ResourceVersion {
				t.Fatalf("existing PVC changed: before %s, after %s, error %v", before.ResourceVersion, after.ResourceVersion, err)
			}
		})
	}
}

func TestSnapshotRestorePreflightRequiresFreeClaimName(t *testing.T) {
	target := &v1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: "ns"}}
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "target-data", Namespace: "ns", UID: "existing-uid"}}
	rs := &v1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: "ns", UID: "restore-uid"},
		Spec:   v1.RestoreSpec{ServerRef: v1.LocalObjectRef{Name: target.Name}, BackupRef: &v1.LocalObjectRef{Name: "backup"}},
		Status: v1.RestoreStatus{SnapshotID: "world"}}
	b := &v1.Backup{Status: v1.BackupStatus{VolumeSnapshotContentName: "content"}}
	scheme := scrapeScheme(t)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rs, claim).WithStatusSubresource(rs).Build()
	r := &RestoreReconciler{Client: cl, APIReader: cl, Scheme: scheme}
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(rs), rs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.reconcileVolumeSnapshotRestore(t.Context(), rs, b); err != nil {
		t.Fatal(err)
	}
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(rs), rs); err != nil {
		t.Fatal(err)
	}
	if rs.Status.Phase != v1.RestorePhaseFailed || !strings.Contains(rs.Status.Message, claim.Name) || !strings.Contains(rs.Status.Message, string(claim.UID)) {
		t.Fatalf("missing target claim conflict: %+v", rs.Status)
	}
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(target), target); !apierrors.IsNotFound(err) {
		t.Fatalf("preflight created target: %v", err)
	}
}

func TestSnapshotRestoreResumesOnlyRecordedClaim(t *testing.T) {
	target := &v1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "target", Namespace: "ns", UID: "target-uid"},
		Spec: v1.GameServerSpec{Storage: &v1.GameStorageSpec{DataSource: &v1.GameDataSource{Kind: "VolumeSnapshot", Name: "world"}}}}
	claim := snapshotClaimFixture(target, "world")
	rs := &v1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "restore", Namespace: "ns"},
		Status: v1.RestoreStatus{SnapshotID: "world"}}
	scheme := scrapeScheme(t)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(rs, claim).WithStatusSubresource(rs).Build()
	r := &RestoreReconciler{Client: cl, Scheme: scheme}
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(rs), rs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.observeSnapshotClaim(t.Context(), rs, target); err != nil {
		t.Fatal(err)
	}
	var persisted v1.Restore
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(rs), &persisted); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{"claim-uid", "replacement-uid"} {
		t.Run(uid, func(t *testing.T) {
			observed := claim.DeepCopy()
			observed.UID = types.UID(uid)
			restarted := &RestoreReconciler{Client: cl, APIReader: fake.NewClientBuilder().WithScheme(scheme).WithObjects(observed).Build(), Scheme: scheme}
			_, err := restarted.observeSnapshotClaim(t.Context(), persisted.DeepCopy(), target)
			if uid == "claim-uid" && err != nil || uid != "claim-uid" && !errors.Is(err, errSnapshotClaimConflict) {
				t.Fatalf("observed claim UID %s: %v", uid, err)
			}
		})
	}
}
