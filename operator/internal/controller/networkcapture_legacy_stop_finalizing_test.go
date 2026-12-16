package controller

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// legacyStoppedCapture is a capture a pre-F-259 API completed directly,
// completedAt ago, with no SidecarStopped condition yet.
func legacyStoppedCapture(name string, completedAt time.Time) *gameplanev1alpha1.NetworkCapture {
	nc := stopTestCapture(name, gameplanev1alpha1.CapturePhaseCompleted, false)
	nc.Status.Message = userStoppedMessage
	nc.Status.CompletionTime = &metav1.Time{Time: completedAt}
	return nc
}

// The rolling-upgrade fallback retries a still-finalizing stop like the
// normal path, instead of recording a failed stop and never asking again.
func TestNetworkCaptureLegacyStop_StillFinalizingRetries(t *testing.T) {
	sidecar := &stopRecordingSidecar{stopErr: stillFinalizingErr()}
	nc := legacyStoppedCapture("cap-legacy-flush", time.Now())
	gs := stopTestServer("cap-legacy-flush")
	c := fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithObjects(gs, nc).
		WithStatusSubresource(&gameplanev1alpha1.GameServer{}, &gameplanev1alpha1.NetworkCapture{}).
		Build()
	r := &NetworkCaptureReconciler{Client: c, Scheme: c.Scheme(), SidecarClient: sidecar, CaptureEnabled: true}

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: stopTestNS, Name: nc.Name}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Errorf("RequeueAfter = %s, want a retry while the file is finalizing", res.RequeueAfter)
	}
	if len(sidecar.stopCalls) != 1 {
		t.Errorf("StopCapture calls = %v, want exactly one", sidecar.stopCalls)
	}

	var got gameplanev1alpha1.NetworkCapture
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: stopTestNS, Name: nc.Name}, &got); err != nil {
		t.Fatalf("get capture: %v", err)
	}
	if meta.FindStatusCondition(got.Status.Conditions, "SidecarStopFailed") != nil {
		t.Error("SidecarStopFailed must not be set while the sidecar is still finalizing")
	}
	if meta.IsStatusConditionTrue(got.Status.Conditions, SidecarStoppedCondition) {
		t.Error("SidecarStopped must not be set while the sidecar is still finalizing")
	}
	var gotGS gameplanev1alpha1.GameServer
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: stopTestNS, Name: gs.Name}, &gotGS); err != nil {
		t.Fatalf("get gameserver: %v", err)
	}
	if gotGS.Status.Capture == nil || gotGS.Status.Capture.ActiveCapture == nil {
		t.Errorf("gameserver activeCapture = %+v, want still held", gotGS.Status.Capture)
	}
}

// Past pendingStopUnreachableTimeout after completion the fallback gives up:
// it records SidecarStopFailed and SidecarStopped and releases the lock.
func TestNetworkCaptureLegacyStop_StillFinalizingBounded(t *testing.T) {
	sidecar := &stopRecordingSidecar{stopErr: stillFinalizingErr()}
	nc := legacyStoppedCapture("cap-legacy-stuck", time.Now().Add(-pendingStopUnreachableTimeout-time.Minute))
	got, gs := reconcileStopTest(t, sidecar, stopTestServer("cap-legacy-stuck"), nc)

	if failed := meta.FindStatusCondition(got.Status.Conditions, "SidecarStopFailed"); failed == nil || failed.Status != metav1.ConditionTrue {
		t.Errorf("SidecarStopFailed = %+v, want True", failed)
	}
	if !meta.IsStatusConditionTrue(got.Status.Conditions, SidecarStoppedCondition) {
		t.Error("SidecarStopped must be set once the retry window has passed")
	}
	if gs.Status.Capture != nil && gs.Status.Capture.ActiveCapture != nil {
		t.Errorf("gameserver activeCapture = %q, want released", *gs.Status.Capture.ActiveCapture)
	}
}
