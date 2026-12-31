package controller

import (
	"context"
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestParseCopyOutcome(t *testing.T) {
	if _, ok := parseCopyOutcome(""); ok {
		t.Error("an empty message must read as no report")
	}
	if _, ok := parseCopyOutcome("OOMKilled"); ok {
		t.Error("a message that is not the worker's JSON must read as no report")
	}
	out, ok := parseCopyOutcome(`{"copiedVolumes":[],"error":"disk full"}`)
	if !ok || out.SafetyCopy != "" || out.Error != "disk full" {
		t.Errorf("older worker message = %+v, %v", out, ok)
	}
	out, ok = parseCopyOutcome(`{"copiedVolumes":["primary"],"error":"volume \"mods\": x","safetyCopy":"rolled-back","restoredVolumes":["primary","mods"]}`)
	if !ok || out.SafetyCopy != workerSafetyRolledBack || !slices.Equal(out.RestoredVolumes, []string{"primary", "mods"}) {
		t.Errorf("rolled-back message = %+v, %v", out, ok)
	}
}

// Copy and rollback workers mount the staging claim writable and take the
// safety copy; only their mode differs.
func TestUploadWorkerPodsTakeTheSafetyCopy(t *testing.T) {
	target := uploadTarget{
		gs:      &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "smp", Namespace: "games"}},
		tmpl:    secBackupTemplate(nil),
		volumes: []uploadVolume{{LogicalName: uploadPrimaryLogicalName, ClaimName: "data-smp-0"}},
	}
	r := RestoreReconciler{AgentImage: "agent:test"}
	rs := topFolderRestore("gameplane", "", nil)
	for _, mode := range []string{uploadCopyMode, uploadRollbackMode} {
		pod := r.buildUploadWorkerPod(rs, "w", mode, target, "gameplane", nil, nil)
		if got, ok := copyPodEnv(pod, "ARCHIVE_COPY_SAFETY"); !ok || got != "true" {
			t.Errorf("%s: ARCHIVE_COPY_SAFETY = %q (set %v)", mode, got, ok)
		}
		if !slices.Contains(pod.Spec.Containers[0].Args, mode) && !slices.Contains(pod.Spec.Containers[0].Command, mode) {
			t.Errorf("%s: worker not started in its mode: %v %v", mode, pod.Spec.Containers[0].Command, pod.Spec.Containers[0].Args)
		}
		staging := false
		for _, m := range pod.Spec.Containers[0].VolumeMounts {
			if m.MountPath == uploadStagingDir {
				staging = true
				if m.ReadOnly {
					t.Errorf("%s: staging mounted read-only", mode)
				}
			}
		}
		if !staging {
			t.Errorf("%s: staging claim not mounted", mode)
		}
		if pod.Labels[restoreUIDLabel] != string(rs.UID) {
			t.Errorf("%s: worker not labelled with the restore UID", mode)
		}
	}
	if got := rollbackPodName(rs, 2); got != "rs-rollback-2" {
		t.Errorf("rollbackPodName = %q", got)
	}
}

func keptClaim(name string, mutate func(*corev1.PersistentVolumeClaim)) *corev1.PersistentVolumeClaim {
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
		Name: name, Namespace: "ns",
		Labels: map[string]string{safetyCopyKeptLabel: "true"},
		Annotations: map[string]string{
			recoveryPointRestoreNameAnnotation: "rs",
			recoveryPointRestoreUIDAnnotation:  "uid-1",
			safetyCopyKeepUntilAnnotation:      time.Now().Add(-time.Hour).UTC().Format(time.RFC3339),
		},
	}}
	if mutate != nil {
		mutate(pvc)
	}
	return pvc
}

func TestSafetyCopyCleanup(t *testing.T) {
	cases := []struct {
		name        string
		pvc         *corev1.PersistentVolumeClaim
		wantDeleted bool
	}{
		{"past keep-until", keptClaim("rs-staging", nil), true},
		{"future keep-until", keptClaim("rs-staging", func(p *corev1.PersistentVolumeClaim) {
			p.Annotations[safetyCopyKeepUntilAnnotation] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		}), false},
		{"kept for good", keptClaim("rs-staging", func(p *corev1.PersistentVolumeClaim) {
			delete(p.Annotations, safetyCopyKeepUntilAnnotation)
		}), false},
		{"not the restore's staging claim", keptClaim("data-smp-0", nil), false},
		{"still owned", keptClaim("rs-staging", func(p *corev1.PersistentVolumeClaim) {
			p.OwnerReferences = []metav1.OwnerReference{{APIVersion: "v1", Kind: "Pod", Name: "x", UID: "u"}}
		}), false},
		{"no restore UID", keptClaim("rs-staging", func(p *corev1.PersistentVolumeClaim) {
			delete(p.Annotations, recoveryPointRestoreUIDAnnotation)
		}), false},
		{"not labelled", keptClaim("rs-staging", func(p *corev1.PersistentVolumeClaim) {
			delete(p.Labels, safetyCopyKeptLabel)
		}), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cl := rpcClient(t, tc.pvc)
			r := &SafetyCopyCleanupReconciler{Client: cl}
			key := types.NamespacedName{Namespace: "ns", Name: tc.pvc.Name}
			res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
			if err != nil {
				t.Fatal(err)
			}
			err = cl.Get(context.Background(), key, &corev1.PersistentVolumeClaim{})
			if deleted := apierrors.IsNotFound(err); deleted != tc.wantDeleted {
				t.Fatalf("deleted = %v, want %v (get: %v)", deleted, tc.wantDeleted, err)
			}
			if tc.name == "future keep-until" && (res.RequeueAfter <= 0 || res.RequeueAfter > time.Hour) {
				t.Errorf("requeue after %v, want about an hour", res.RequeueAfter)
			}
		})
	}
}

// A staging claim this Restore solely controls loses its owner reference and
// is labelled for the cleanup; keep-days 0 keeps it for good.
func TestKeepStagingClaim(t *testing.T) {
	for _, days := range []int{0, 7} {
		rs := &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "ns", UID: "uid-1"}}
		yes := true
		pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
			Name: "rs-staging", Namespace: "ns",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: "Restore", Name: "rs", UID: "uid-1", Controller: &yes}},
		}}
		cl := rpcClient(t, pvc)
		r := &RestoreReconciler{Client: cl, SafetyCopyKeepDays: days}
		name, until, err := r.keepStagingClaim(context.Background(), rs)
		if err != nil || name != "rs-staging" {
			t.Fatalf("keepStagingClaim = %q, %v", name, err)
		}
		var got corev1.PersistentVolumeClaim
		if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "rs-staging"}, &got); err != nil {
			t.Fatal(err)
		}
		if len(got.OwnerReferences) != 0 || !keptSafetyCopyClaim(&got) {
			t.Fatalf("days %d: claim not kept: %+v", days, got.ObjectMeta)
		}
		if (until == nil) != (days == 0) {
			t.Errorf("days %d: keep until %v", days, until)
		}
		if until != nil && time.Until(until.Time) < 6*24*time.Hour {
			t.Errorf("days %d: keep until %v is too early", days, until)
		}
	}
}
