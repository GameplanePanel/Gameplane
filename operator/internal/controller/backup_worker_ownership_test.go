package controller

import (
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestSharedRecoveryClaimsCannotPassLayoutOrMountValidation(t *testing.T) {
	ctx := t.Context()
	c, gs, b, _ := recoveryFixture(t)
	var claim corev1.PersistentVolumeClaim
	key := client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-data"}
	if err := c.Get(ctx, key, &claim); err != nil {
		t.Fatal(err)
	}
	if err := verifyPrimaryCaptureClaim(ctx, c, gs, b); err != nil {
		t.Fatal(err)
	}
	claim.OwnerReferences = append(claim.OwnerReferences, metav1.OwnerReference{UID: "additional"})
	if err := c.Update(ctx, &claim); err != nil {
		t.Fatal(err)
	}
	if _, err := recoveryLayout(ctx, c, gs); err == nil {
		t.Fatal("included a shared recovery volume")
	}
	if err := validateMountedRecoveryClaims(ctx, c, gs, b.Status.CaptureManifest.Volumes); err == nil {
		t.Fatal("authorized an existing but now shared mount")
	}
	if err := verifyPrimaryCaptureClaim(ctx, c, gs, b); err == nil {
		t.Fatal("authorized primary copy after ownership changed")
	}
}

func TestBackupSourceAndGateRequireExclusiveControl(t *testing.T) {
	ctx := t.Context()
	r, _ := guardFixtureWorkers(t, false, guardBackup("scope"))
	budgetPass(t, r, "scope")
	b := guardGetBackup(t, r, "scope")
	gs, err := r.ownedBackupTarget(ctx, b)
	if err != nil || gs == nil {
		t.Fatalf("missing bound target: %v", err)
	}
	var ss appsv1.StatefulSet
	if err := r.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		t.Fatal(err)
	}
	ss.OwnerReferences = append(ss.OwnerReferences, metav1.OwnerReference{UID: "other"})
	if err := r.Update(ctx, &ss); err != nil {
		t.Fatal(err)
	}
	if _, err := r.prepareBackupWorkerSource(ctx, b, gs); !errors.Is(err, errBackupSourceChanged) {
		t.Fatalf("accepted shared source: %v", err)
	}
	var gate corev1.ConfigMap
	key := client.ObjectKey{Namespace: b.Namespace, Name: backupStartConfigMapName(b)}
	if err := r.Get(ctx, key, &gate); err != nil {
		t.Fatal(err)
	}
	gate.OwnerReferences = nil
	gate.Data[backupStartTokenKey] = "other-operation"
	if err := r.Update(ctx, &gate); err != nil {
		t.Fatal(err)
	}
	if err := r.revokeBackupStart(ctx, b); err != nil {
		t.Fatal(err)
	}
	var current corev1.ConfigMap
	if err := r.Get(ctx, key, &current); err != nil || current.ResourceVersion != gate.ResourceVersion || current.Data[backupStartTokenKey] != "other-operation" {
		t.Fatalf("changed foreign authorization gate: %v", err)
	}
}

func TestVolumeWorkerChecksAllClaimsBeforePlacement(t *testing.T) {
	ctx := t.Context()
	c, gs, _, _ := recoveryFixture(t)
	tmpl := &gp.GameTemplate{Spec: gp.GameTemplateSpec{RequiredNodeArchitecture: "amd64"}}
	pod := &corev1.PodSpec{}
	for _, name := range []string{gs.Name + "-data", gs.Name + "-extra-world"} {
		var pvc corev1.PersistentVolumeClaim
		if err := c.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: name}, &pvc); err != nil {
			t.Fatal(err)
		}
		if len(pod.Volumes) == 0 {
			pvc.Spec.VolumeName = ""
		} else {
			pvc.OwnerReferences = nil
		}
		if err := c.Update(ctx, &pvc); err != nil {
			t.Fatal(err)
		}
		pod.Volumes = append(pod.Volumes, corev1.Volume{VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: name}}})
	}
	var policy *GameWorkloadPolicy
	for _, template := range []*gp.GameTemplate{nil, tmpl} {
		if err := policy.placeVolumeWorker(ctx, c, gs, template, pod, nil); err == nil {
			t.Fatal("placement allowed an unrelated second volume")
		}
	}
}

func TestBackupWorkerWaitsForOwnedClaimAndRejectsForeignClaims(t *testing.T) {
	for _, state := range []string{"missing", "unowned", "shared"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			b := guardBackup("scope")
			r, _ := guardFixtureWorkers(t, false, b)
			var pvc corev1.PersistentVolumeClaim
			if err := r.Get(ctx, client.ObjectKey{Namespace: b.Namespace, Name: "server-data"}, &pvc); err != nil {
				t.Fatal(err)
			}
			if state == "missing" {
				if err := r.Delete(ctx, &pvc); err != nil {
					t.Fatal(err)
				}
			} else {
				if state == "unowned" {
					pvc.OwnerReferences = nil
				} else {
					pvc.OwnerReferences = append(pvc.OwnerReferences, metav1.OwnerReference{UID: "other"})
				}
				if err := r.Update(ctx, &pvc); err != nil {
					t.Fatal(err)
				}
			}
			budgetPass(t, r, b.Name)
			var job batchv1.Job
			if err := r.Get(ctx, backupJobKey(b), &job); !apierrors.IsNotFound(err) {
				t.Fatalf("unexpected copy worker: %v", err)
			}
			if state == "missing" {
				pvc.ResourceVersion = ""
				pvc.Spec.VolumeName = ""
				if err := r.Create(ctx, &pvc); err != nil {
					t.Fatal(err)
				}
				budgetPass(t, r, b.Name)
				if err := r.Get(ctx, backupJobKey(b), &job); err != nil {
					t.Fatalf("worker did not resume once the unbound owned claim was created: %v", err)
				}
			}
		})
	}
}

func TestRestoreGateAndBackupForgetDoNotAdoptOrphans(t *testing.T) {
	ctx := t.Context()
	r, _, rs := restoreLifecycleFixture(t)
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: restoreStartName(rs), Namespace: rs.Namespace, UID: "gate"}}
	if err := r.Create(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if _, err := r.restoreRecoveryGate(ctx, rs); err == nil {
		t.Fatal("adopted an unowned restore gate")
	}
	b := forgetBackup()
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: forgetJobName(b.Name), Namespace: b.Namespace, UID: "foreign"}, Status: batchv1.JobStatus{Succeeded: 1}}
	br, _ := newForgetReconciler(t, b, job)
	if _, err := br.runForgetJob(ctx, b); err == nil {
		t.Fatal("trusted a successful unowned forget job")
	}
	var current batchv1.Job
	if err := br.Get(ctx, client.ObjectKeyFromObject(job), &current); err != nil || len(current.OwnerReferences) != 0 {
		t.Fatalf("modified unowned forget job: %v", err)
	}
}
