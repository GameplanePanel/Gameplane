package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/agent"
)

// stillFinalizingErr is the capture sidecar's answer to a stop that found the
// capture file still being closed by another path.
func stillFinalizingErr() error {
	return &agent.HTTPError{Op: "stop capture", StatusCode: 503, Body: "capture is still finalizing\n"}
}

// While the sidecar says the file is still being closed, the capture must not
// be completed (its file would be offered for download half-written): the
// reconcile asks again shortly and keeps the GameServer's capture lock.
func TestNetworkCaptureStopRequested_StillFinalizingRetries(t *testing.T) {
	sidecar := &stopRecordingSidecar{stopErr: stillFinalizingErr()}
	nc := withStopRequestedAt(stopTestCapture("cap-flush", gameplanev1alpha1.CapturePhaseRunning, true), time.Now())
	gs := stopTestServer("cap-flush")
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
	if got.Status.Phase != gameplanev1alpha1.CapturePhaseRunning {
		t.Errorf("phase = %q, want still Running", got.Status.Phase)
	}
	if meta.FindStatusCondition(got.Status.Conditions, "SidecarStopFailed") != nil {
		t.Error("SidecarStopFailed must not be set while the sidecar is still finalizing")
	}
	var gotGS gameplanev1alpha1.GameServer
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: stopTestNS, Name: gs.Name}, &gotGS); err != nil {
		t.Fatalf("get gameserver: %v", err)
	}
	if gotGS.Status.Capture == nil || gotGS.Status.Capture.ActiveCapture == nil {
		t.Errorf("gameserver activeCapture = %+v, want still held", gotGS.Status.Capture)
	}
}

// The retry is bounded like an unreachable sidecar: past
// pendingStopUnreachableTimeout the capture completes with SidecarStopFailed,
// so the capture lock is never held forever.
func TestNetworkCaptureStopRequested_StillFinalizingBounded(t *testing.T) {
	sidecar := &stopRecordingSidecar{stopErr: stillFinalizingErr()}
	nc := withStopRequestedAt(stopTestCapture("cap-stuck", gameplanev1alpha1.CapturePhaseRunning, true),
		time.Now().Add(-pendingStopUnreachableTimeout-time.Minute))
	got, gs := reconcileStopTest(t, sidecar, stopTestServer("cap-stuck"), nc)

	assertUserStopCompleted(t, got, "stopped")
	failed := meta.FindStatusCondition(got.Status.Conditions, "SidecarStopFailed")
	if failed == nil || failed.Status != metav1.ConditionTrue {
		t.Errorf("SidecarStopFailed condition = %+v, want True", failed)
	}
	if gs.Status.Capture == nil || gs.Status.Capture.ActiveCapture != nil {
		t.Errorf("gameserver activeCapture = %+v, want released (nil)", gs.Status.Capture)
	}
}

func TestIsCaptureStillFinalizingError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"sidecar 503 still finalizing", stillFinalizingErr(), true},
		{"other 503", &agent.HTTPError{StatusCode: 503, Body: "service unavailable"}, false},
		{"still finalizing with another status", &agent.HTTPError{StatusCode: 500, Body: "capture is still finalizing"}, false},
		{"not an HTTP error", errors.New("capture is still finalizing"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCaptureStillFinalizingError(tc.err); got != tc.want {
				t.Errorf("isCaptureStillFinalizingError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
