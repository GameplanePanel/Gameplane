package controller

import (
	"context"
	"slices"
	"strings"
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

func TestPodTakesSafetyCopy(t *testing.T) {
	withEnv := func(env ...corev1.EnvVar) *corev1.Pod {
		return &corev1.Pod{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "worker", Env: env}}}}
	}
	if !podTakesSafetyCopy(withEnv(corev1.EnvVar{Name: "ARCHIVE_COPY_SAFETY", Value: "true"})) {
		t.Error("a copy Pod with ARCHIVE_COPY_SAFETY=true takes the safety copy")
	}
	for _, pod := range []*corev1.Pod{withEnv(), withEnv(corev1.EnvVar{Name: "ARCHIVE_COPY_SAFETY", Value: "false"})} {
		if podTakesSafetyCopy(pod) {
			t.Errorf("copy Pod %+v of an older operator takes no safety copy", pod.Spec.Containers[0].Env)
		}
	}
}

func TestRollbackFailedAt(t *testing.T) {
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for value, want := range map[string]bool{
		"2@" + at.Format(time.RFC3339): true,
		"1@" + at.Format(time.RFC3339): false,
		"2@yesterday":                  false,
		"2":                            false,
		"":                             false,
	} {
		rs := &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{rollbackFailedAtAnnotation: value}}}
		got, ok := rollbackFailedAt(rs, 2)
		if ok != want || (ok && !got.Equal(at)) {
			t.Errorf("rollbackFailedAt(%q) = %v, %t; want %t", value, got, ok, want)
		}
	}
}

// Recording a failed rollback writes only the metadata: the status the caller
// changed in memory is kept for its own status write.
func TestRecordRollbackFailedKeepsTheStatus(t *testing.T) {
	stored := &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "ns", UID: "uid-1"}}
	cl := rpcClient(t, stored)
	r := &RestoreReconciler{Client: cl}
	var rs gameplanev1alpha1.Restore
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "rs"}, &rs); err != nil {
		t.Fatal(err)
	}
	safetyCopy(&rs).LastRollbackError = "the rollback worker disappeared"
	if err := r.recordRollbackFailed(context.Background(), &rs, 2); err != nil {
		t.Fatal(err)
	}
	if got, ok := rollbackFailedAt(&rs, 2); !ok || time.Since(got) > time.Minute {
		t.Fatalf("failed-at = %v, %t", got, ok)
	}
	if sc := rs.Status.Upload.SafetyCopy; sc == nil || sc.LastRollbackError != "the rollback worker disappeared" {
		t.Fatalf("in-memory status lost: %+v", rs.Status.Upload)
	}
	var got gameplanev1alpha1.Restore
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "rs"}, &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := rollbackFailedAt(&got, 2); !ok {
		t.Fatalf("annotation not stored: %v", got.Annotations)
	}
}

func TestMarkCopyWithoutSafety(t *testing.T) {
	stored := &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "ns", UID: "uid-1"}}
	cl := rpcClient(t, stored)
	r := &RestoreReconciler{Client: cl}
	var rs gameplanev1alpha1.Restore
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "rs"}, &rs); err != nil {
		t.Fatal(err)
	}
	if copyWithoutSafety(&rs) {
		t.Fatal("a new Restore is marked")
	}
	for range 2 {
		if res, err := r.markCopyWithoutSafety(context.Background(), &rs); err != nil || res.RequeueAfter != uploadPollInterval {
			t.Fatalf("markCopyWithoutSafety = %+v, %v", res, err)
		}
	}
	var got gameplanev1alpha1.Restore
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "ns", Name: "rs"}, &got); err != nil {
		t.Fatal(err)
	}
	if !copyWithoutSafety(&got) {
		t.Fatalf("mark not stored: %v", got.Annotations)
	}
}

func TestSetSafetyCopyVolumesHoldsSixVolumes(t *testing.T) {
	sc := &gameplanev1alpha1.RestoreSafetyCopyStatus{}
	names := []string{"primary", "extra-1", "extra-2", "extra-3", "extra-4", "loader", "seventh"}
	setSafetyCopyVolumes(sc, names, gameplanev1alpha1.SafetyCopyVolumeReplacing)
	if len(sc.Volumes) != 6 || sc.Volumes[5].Name != "loader" {
		t.Fatalf("volumes = %+v", sc.Volumes)
	}
}

// A failed restore starts the server again only when no volume changed
// (spec 048 FR-002).
func TestFailedUnchanged(t *testing.T) {
	vol := func(state gameplanev1alpha1.SafetyCopyVolumeState) gameplanev1alpha1.SafetyCopyVolume {
		return gameplanev1alpha1.SafetyCopyVolume{Name: "data", State: state}
	}
	for _, tc := range []struct {
		name  string
		phase gameplanev1alpha1.RestorePhase
		sc    *gameplanev1alpha1.RestoreSafetyCopyStatus
		want  bool
	}{
		{"no safety copy", gameplanev1alpha1.RestorePhaseFailed, nil, false},
		{"removed, nothing saved", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyRemoved}, true},
		{"removed, only saved", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyRemoved, Volumes: []gameplanev1alpha1.SafetyCopyVolume{vol(gameplanev1alpha1.SafetyCopyVolumeSaving), vol(gameplanev1alpha1.SafetyCopyVolumeSaved)}}, true},
		{"removed after a success", gameplanev1alpha1.RestorePhaseSucceeded, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyRemoved}, false},
		{"a volume replaced", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyRemoved, Volumes: []gameplanev1alpha1.SafetyCopyVolume{vol(gameplanev1alpha1.SafetyCopyVolumeReplaced)}}, false},
		{"a volume put back", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyRemoved, Volumes: []gameplanev1alpha1.SafetyCopyVolume{vol(gameplanev1alpha1.SafetyCopyVolumeRestored)}}, false},
		{"rolled back", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyRolledBack}, false},
		{"kept", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyKept}, false},
		{"lost", gameplanev1alpha1.RestorePhaseFailed, &gameplanev1alpha1.RestoreSafetyCopyStatus{Phase: gameplanev1alpha1.SafetyCopyLost}, false},
	} {
		rs := &gameplanev1alpha1.Restore{Status: gameplanev1alpha1.RestoreStatus{Phase: tc.phase, Upload: &gameplanev1alpha1.RestoreUploadStatus{SafetyCopy: tc.sc}}}
		if got := failedUnchanged(rs); got != tc.want {
			t.Errorf("%s: failedUnchanged = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A safety copy whose staging claim is gone is reported Lost, not Kept.
func TestKeepForFailureWithoutClaimIsLost(t *testing.T) {
	rs := &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "rs", Namespace: "ns", UID: "uid-1"}}
	safetyCopy(rs).Phase = gameplanev1alpha1.SafetyCopyTaking
	r := &RestoreReconciler{Client: rpcClient(t)}
	text, err := r.keepForFailure(context.Background(), rs)
	if err != nil {
		t.Fatal(err)
	}
	if safetyCopyPhase(rs) != gameplanev1alpha1.SafetyCopyLost || !strings.Contains(text, "may be partly replaced") {
		t.Fatalf("phase %q, text %q", safetyCopyPhase(rs), text)
	}
}
