package controller

import (
	"context"
	"errors"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// legacyWipePod is a wipe worker from before Pods carried the server UID label.
func legacyWipePod(gs *gameplanev1alpha1.GameServer, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy-worker", Namespace: gs.Namespace,
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: gs.Name + "-wipe", UID: "old-job", Controller: ownerBoolPtr(true)}}},
		Spec: corev1.PodSpec{Volumes: []corev1.Volume{{Name: "data", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: gs.Name + "-data"}}}}},
		Status: corev1.PodStatus{Phase: phase},
	}
}

// scanWipeWorkers takes one fresh inventory and reports whether it was busy
// and whether it searched the whole namespace.
func scanWipeWorkers(t *testing.T, r *GameServerReconciler, reader *wipeInventoryReader, gs *gameplanev1alpha1.GameServer) (busy, full bool) {
	t.Helper()
	reader.podLists, reader.filteredPodLists = 0, 0
	var workers wipeWorkerState
	if err := r.loadWipeWorkers(t.Context(), gs, &workers); err != nil {
		t.Fatal(err)
	}
	if reader.podLists+reader.filteredPodLists != 1 {
		t.Fatalf("one inventory listed Pods %d times", reader.podLists+reader.filteredPodLists)
	}
	return workers.busy, reader.podLists == 1
}

func TestWipeLegacyPodKeepsFullScanUntilRemoved(t *testing.T) {
	for _, phase := range []corev1.PodPhase{corev1.PodRunning, corev1.PodSucceeded} {
		t.Run(string(phase), func(t *testing.T) {
			s := wipeScheme(t)
			gs := wipeGameServer(false, "")
			pod := legacyWipePod(gs, phase)
			c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs, pod).Build()
			reader := &wipeInventoryReader{Reader: c}
			r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
			for pass := range 2 {
				if busy, full := scanWipeWorkers(t, r, reader, gs); busy != (phase == corev1.PodRunning) || !full {
					t.Fatalf("pass %d with a legacy pod: busy=%t full=%t", pass, busy, full)
				}
			}
			if err := c.Delete(t.Context(), pod); err != nil {
				t.Fatal(err)
			}
			if busy, full := scanWipeWorkers(t, r, reader, gs); busy || !full {
				t.Fatalf("scan that proves the legacy pod is gone: busy=%t full=%t", busy, full)
			}
			if busy, full := scanWipeWorkers(t, r, reader, gs); busy || full {
				t.Fatalf("scan after the legacy pod is gone: busy=%t full=%t", busy, full)
			}
		})
	}
}

func TestWipeLegacyJobRestoresFullScan(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	if busy, full := scanWipeWorkers(t, r, reader, gs); busy || !full {
		t.Fatalf("first scan: busy=%t full=%t", busy, full)
	}
	// The Job has failed for good, so only its unlabeled Pod is still busy.
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-wipe", Namespace: gs.Namespace, UID: "old-job"},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}}}
	if err := controllerutil.SetControllerReference(gs, job, s); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), legacyWipePod(gs, corev1.PodRunning)); err != nil {
		t.Fatal(err)
	}
	if busy, full := scanWipeWorkers(t, r, reader, gs); !busy || !full {
		t.Fatalf("scan with a Job that does not label its Pods: busy=%t full=%t", busy, full)
	}
	// The Job's Pod outlives it. The earlier clean scan no longer counts.
	if err := c.Delete(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if busy, full := scanWipeWorkers(t, r, reader, gs); !busy || !full {
		t.Fatalf("scan with an orphaned legacy Pod: busy=%t full=%t", busy, full)
	}
}

func TestWipeLabeledJobKeepsLabeledScan(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	scanWipeWorkers(t, r, reader, gs)
	labels := map[string]string{wipeUIDLabel: string(gs.UID), wipeTokenLabel: "token"}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-wipe", Namespace: gs.Namespace, UID: "job", Labels: labels},
		Spec:   batchv1.JobSpec{Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: labels}}},
		Status: batchv1.JobStatus{Active: 1}}
	if err := controllerutil.SetControllerReference(gs, job, s); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if busy, full := scanWipeWorkers(t, r, reader, gs); !busy || full {
		t.Fatalf("scan with a labeled Job: busy=%t full=%t", busy, full)
	}
}

func TestWipeLegacyCheckDoesNotCoverRecreatedServer(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	scanWipeWorkers(t, r, reader, gs)
	replacement := gs.DeepCopy()
	replacement.UID = "replacement"
	if _, full := scanWipeWorkers(t, r, reader, replacement); !full {
		t.Fatal("a server recreated under the same name skipped its first full scan")
	}
	key := client.ObjectKeyFromObject(gs)
	if err := c.Delete(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.wipeLegacyChecked.Load(key); ok {
		t.Fatal("a deleted server kept its entry")
	}
}

// secondWipeServer adds another server to the namespace of gs.
func secondWipeServer(t *testing.T, c client.Client, gs *gameplanev1alpha1.GameServer) *gameplanev1alpha1.GameServer {
	t.Helper()
	other := gs.DeepCopy()
	other.Name, other.UID, other.ResourceVersion = gs.Name+"-two", "second-server", ""
	if err := c.Create(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	return other
}

func TestWipeNamespaceScanIsSharedByServers(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	other := secondWipeServer(t, c, gs)
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	if busy, full := scanWipeWorkers(t, r, reader, gs); busy || !full {
		t.Fatalf("first server of the namespace: busy=%t full=%t", busy, full)
	}
	if busy, full := scanWipeWorkers(t, r, reader, other); busy || full {
		t.Fatalf("second server listed every Pod again: busy=%t full=%t", busy, full)
	}
}

func TestWipeNamespaceScanKeepsFullScanForLegacyServer(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	other := secondWipeServer(t, c, gs)
	pod := legacyWipePod(other, corev1.PodRunning)
	if err := c.Create(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	if busy, full := scanWipeWorkers(t, r, reader, gs); busy || !full {
		t.Fatalf("first server of the namespace: busy=%t full=%t", busy, full)
	}
	for pass := range 2 {
		if busy, full := scanWipeWorkers(t, r, reader, other); !busy || !full {
			t.Fatalf("pass %d of the server with a legacy pod: busy=%t full=%t", pass, busy, full)
		}
	}
	if err := c.Delete(t.Context(), pod); err != nil {
		t.Fatal(err)
	}
	if busy, full := scanWipeWorkers(t, r, reader, other); busy || !full {
		t.Fatalf("scan that proves the legacy pod is gone: busy=%t full=%t", busy, full)
	}
	if busy, full := scanWipeWorkers(t, r, reader, other); busy || full {
		t.Fatalf("scan after the legacy pod is gone: busy=%t full=%t", busy, full)
	}
}

func TestWipeNamespaceScanIsRetriedAfterError(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	other := secondWipeServer(t, c, gs)
	failing := &GameServerReconciler{Client: c, APIReader: failingPodLister{Reader: c}, Scheme: s}
	var workers wipeWorkerState
	if err := failing.loadWipeWorkers(t.Context(), gs, &workers); err == nil {
		t.Fatal("failed list returned an inventory")
	}
	reader := &wipeInventoryReader{Reader: c}
	failing.APIReader = reader
	if _, full := scanWipeWorkers(t, failing, reader, other); !full {
		t.Fatal("a failed namespace list was taken as a result")
	}
}

type failingPodLister struct{ client.Reader }

func (failingPodLister) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return errors.New("list failed")
}

func TestWipeNamespaceScanRemembersJobWithoutPod(t *testing.T) {
	s := wipeScheme(t)
	gs := wipeGameServer(false, "")
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(gs).Build()
	other := secondWipeServer(t, c, gs)
	// A Job from before Pods carried the UID label, between two Pods.
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: other.Name + "-wipe", Namespace: other.Namespace, UID: "old-job"}}
	if err := c.Create(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	reader := &wipeInventoryReader{Reader: c}
	r := &GameServerReconciler{Client: c, APIReader: reader, Scheme: s}
	if busy, full := scanWipeWorkers(t, r, reader, gs); busy || !full {
		t.Fatalf("first server of the namespace: busy=%t full=%t", busy, full)
	}
	// The Job makes its Pod and goes away before the other server's first pass.
	if err := c.Create(t.Context(), legacyWipePod(other, corev1.PodRunning)); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if busy, full := scanWipeWorkers(t, r, reader, other); !busy || !full {
		t.Fatalf("server whose legacy Job made a Pod after the namespace list: busy=%t full=%t", busy, full)
	}
}
