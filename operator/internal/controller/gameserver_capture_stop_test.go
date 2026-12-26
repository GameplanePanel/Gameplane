package controller

import (
	"context"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

type captureStopReads struct {
	client.Reader
	gets, lists int
}

func (r *captureStopReads) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	r.gets++
	return r.Reader.Get(ctx, key, obj, opts...)
}

func (r *captureStopReads) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.lists++
	return r.Reader.List(ctx, list, opts...)
}

func captureStopCache(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	return fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(objects...).
		WithIndex(&gp.NetworkCapture{}, captureStopOwnerIndex, captureStopOwner).Build()
}

func settledCaptureServer() *gp.GameServer {
	gs := stopTestServer("")
	gs.Generation = 3
	gs.Status.ObservedGeneration = gs.Generation
	gs.Status.Capture = &gp.CaptureStatus{}
	return gs
}

func TestCaptureStopOwnerRejectsMalformedIndexInputs(t *testing.T) {
	valid := stopTestCapture("active", gp.CapturePhaseRunning, false)
	missingUID := valid.DeepCopy()
	missingUID.OwnerReferences[0].UID = ""
	for _, tc := range []struct {
		name string
		obj  client.Object
	}{
		{"nil", nil},
		{"typed nil", (*gp.NetworkCapture)(nil)},
		{"wrong kind", &gp.GameServer{ObjectMeta: valid.ObjectMeta}},
		{"missing owner UID", missingUID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if keys := captureStopOwner(tc.obj); len(keys) != 0 {
				t.Fatalf("unexpected owner index keys: %v", keys)
			}
		})
	}
	if keys := captureStopOwner(valid); len(keys) != 1 || keys[0] != string(valid.OwnerReferences[0].UID) {
		t.Fatalf("expected only the live capture's owner UID, got %v", keys)
	}
}

func TestDisabledCaptureHeartbeatsAvoidLiveInventory(t *testing.T) {
	gs := settledCaptureServer()
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(gs).WithStatusSubresource(gs).Build()
	live := &captureStopReads{Reader: c}
	foreign := stopTestCapture("foreign", gp.CapturePhaseRunning, false)
	foreign.OwnerReferences[0].UID = "other-server"
	otherNamespace := stopTestCapture("other", gp.CapturePhaseRunning, false)
	otherNamespace.Namespace = "other"
	cache := captureStopCache(t, foreign, otherNamespace,
		stopTestCapture("stopping", gp.CapturePhaseRunning, true),
		stopTestCapture("finished", gp.CapturePhaseCompleted, false))
	r := &GameServerReconciler{Client: c, APIReader: live, captureIndex: cache}
	for i := range 20 {
		beat := metav1.NewTime(time.Unix(1000+int64(i)*20, 0))
		gs.Status.Agent = &gp.AgentStatus{LastHeartbeat: &beat}
		if err := r.reconcileCapture(t.Context(), gs); err != nil {
			t.Fatal(err)
		}
	}
	if live.lists != 0 || live.gets != 0 {
		t.Fatalf("settled disabled server made %d live LISTs and %d GETs", live.lists, live.gets)
	}
}

func TestCaptureDisableFindsUncachedRequests(t *testing.T) {
	for _, state := range []string{"new generation", "previously ready", "active capture"} {
		t.Run(state, func(t *testing.T) {
			gs := settledCaptureServer()
			nc := stopTestCapture("pending", gp.CapturePhasePending, false)
			switch state {
			case "new generation":
				gs.Generation++
			case "previously ready":
				gs.Status.Capture.Ready = true
			case "active capture":
				gs.Status.Capture.ActiveCapture = &nc.Name
			}
			c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(gs, nc).WithStatusSubresource(gs, nc).Build()
			live := &captureStopReads{Reader: c}
			r := &GameServerReconciler{Client: c, APIReader: live, captureIndex: captureStopCache(t)}
			if err := r.reconcileCapture(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(nc), nc); err != nil {
				t.Fatal(err)
			}
			if live.lists != 1 || nc.Annotations[stopRequestedAnnotation] == "" || nc.Status.Phase != gp.CapturePhasePending ||
				gs.Status.Capture.ActiveCapture != nil || gs.Status.Capture.Ready {
				t.Fatalf("disable missed pending capture: lists=%d phase=%s status=%+v", live.lists, nc.Status.Phase, gs.Status.Capture)
			}
		})
	}
}

func TestCaptureStopRechecksIndexedCandidates(t *testing.T) {
	for _, change := range []string{"unchanged", "deleted", "replaced", "new owner", "completed", "already stopped", "server replaced", "server enabled"} {
		t.Run(change, func(t *testing.T) {
			gs := settledCaptureServer()
			cached := stopTestCapture("active", gp.CapturePhaseRunning, false)
			current, nc := gs.DeepCopy(), cached.DeepCopy()
			switch change {
			case "replaced":
				nc.UID = "new-capture"
			case "new owner":
				nc.OwnerReferences[0].UID = "new-owner"
			case "completed":
				nc.Status.Phase = gp.CapturePhaseCompleted
			case "already stopped":
				nc.Annotations = map[string]string{stopRequestedAnnotation: "2026-09-25T10:00:00Z"}
			case "server replaced":
				current.UID = "new-server"
			case "server enabled":
				current.Generation++
				current.Spec.Capture = &gp.CaptureConfiguration{Enabled: true}
			}
			builder := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(current).WithStatusSubresource(current, nc)
			if change != "deleted" {
				builder.WithObjects(nc)
			}
			c := builder.Build()
			live := &captureStopReads{Reader: c}
			r := &GameServerReconciler{Client: c, APIReader: live, captureIndex: captureStopCache(t, cached)}
			err := r.stopActiveCaptures(t.Context(), gs)
			if change == "server enabled" || change == "server replaced" {
				if !apierrors.IsConflict(err) {
					t.Fatalf("server changed before patch: got %v, want conflict", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if live.lists != 0 || live.gets < 1 || live.gets > 2 {
				t.Fatalf("one indexed candidate caused %d live LISTs and %d GETs", live.lists, live.gets)
			}
			if (gs.Status.Capture.LastCaptureTime != nil) != (change == "unchanged") {
				t.Fatal("capture time must advance only on a new stop")
			}
			if change == "deleted" {
				return
			}
			before := nc.Annotations[stopRequestedAnnotation]
			if err := c.Get(t.Context(), client.ObjectKeyFromObject(nc), nc); err != nil {
				t.Fatal(err)
			}
			after := nc.Annotations[stopRequestedAnnotation]
			if change == "unchanged" && after == "" || change != "unchanged" && after != before {
				t.Fatalf("unexpected stop annotation change from %q to %q", before, after)
			}
		})
	}
}
