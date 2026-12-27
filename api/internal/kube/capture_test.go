package kube

import (
	"context"
	"errors"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8stesting "k8s.io/client-go/testing"
)

// newCaptureFake builds a dynamic fake client that knows the NetworkCapture
// GVR, mirroring handlers/capture_test.go's fakeCaptureClient setup.
func newCaptureFake(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	scm := runtime.NewScheme()
	gvkr := map[schema.GroupVersionResource]string{
		GVRNetworkCapture: "NetworkCaptureList",
	}
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scm, gvkr, objs...)
}

func createTestCapture(t *testing.T, dyn *dynamicfake.FakeDynamicClient) (*NetworkCapture, error) {
	t.Helper()
	c := &Client{Dynamic: dyn}
	dur := &metav1.Duration{Duration: time.Minute}
	size := resource.NewQuantity(1048576, resource.BinarySI)
	ttl := int32(86400)
	return c.CreateNetworkCapture(context.Background(),
		"gameplane-games", "cap-test", "alpha", "uid-1", nil, dur, size, &ttl)
}

// TestCreateNetworkCapture_RetriesOnConflict covers the arm64 CI failure
// this retry exists for: the reconciler writes the freshly-created
// NetworkCapture's status between our Create and our UpdateStatus, so the
// first UpdateStatus 409s. The call must recover rather than surface the
// conflict to the handler.
func TestCreateNetworkCapture_RetriesOnConflict(t *testing.T) {
	dyn := newCaptureFake()
	var updates int
	dyn.PrependReactor("update", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates++
		if updates == 1 {
			return true, nil, apierrors.NewConflict(
				GVRNetworkCapture.GroupResource(), "cap-test", nil)
		}
		return false, nil, nil
	})

	got, err := createTestCapture(t, dyn)
	if err != nil {
		t.Fatalf("create network capture: %v", err)
	}
	if got == nil {
		t.Fatal("returned capture is nil with a nil error")
	}
	if got.Status.Phase != CapturePhasePending {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, CapturePhasePending)
	}
	if updates != 2 {
		t.Fatalf("update attempts = %d, want 2 (one conflict, one success)", updates)
	}
}

func TestCreateCaptureConflictCannotAdoptReplacement(t *testing.T) {
	dyn := newCaptureFake()
	updates := 0
	dyn.PrependReactor("update", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates++
		return true, nil, apierrors.NewConflict(GVRNetworkCapture.GroupResource(), "cap-test", nil)
	})
	dyn.PrependReactor("get", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"name": "cap-test", "namespace": "gameplane-games", "uid": "replacement"}, "status": map[string]any{"phase": "Running"}}}, nil
	})
	if got, err := createTestCapture(t, dyn); err == nil || got != nil || updates != 1 {
		t.Fatalf("replacement was adopted: %+v err=%v updates=%d", got, err, updates)
	}
}

// TestCreateNetworkCapture_ConflictKeepsReconcilerPhase asserts the retry
// never writes Pending over a phase the reconciler already advanced past:
// re-driving a Running capture through the operator's Pending branch would
// start the capture on the sidecar twice.
func TestCreateNetworkCapture_ConflictKeepsReconcilerPhase(t *testing.T) {
	dyn := newCaptureFake()
	var updates int
	dyn.PrependReactor("update", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
		updates++
		return true, nil, apierrors.NewConflict(
			GVRNetworkCapture.GroupResource(), "cap-test", nil)
	})
	dyn.PrependReactor("get", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "NetworkCapture",
			"metadata": map[string]any{
				"name":      "cap-test",
				"namespace": "gameplane-games",
			},
			"status": map[string]any{"phase": string(CapturePhaseRunning)},
		}}, nil
	})

	got, err := createTestCapture(t, dyn)
	if err != nil {
		t.Fatalf("create network capture: %v", err)
	}
	if got.Status.Phase != CapturePhaseRunning {
		t.Fatalf("phase = %q, want the reconciler's %q left intact",
			got.Status.Phase, CapturePhaseRunning)
	}
	if updates != 1 {
		t.Fatalf("update attempts = %d, want 1 (no write over the reconciler's phase)", updates)
	}
}

// TestCreateNetworkCapture_NonConflictErrorPropagates guards the nil-result
// path: a non-conflict UpdateStatus failure must return an error and never
// dereference the unset result.
func TestCreateNetworkCapture_NonConflictErrorPropagates(t *testing.T) {
	dyn := newCaptureFake()
	dyn.PrependReactor("update", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewInternalError(errors.New("boom"))
	})

	got, err := createTestCapture(t, dyn)
	if err == nil {
		t.Fatalf("want an error, got capture %+v", got)
	}
	if got != nil {
		t.Fatalf("want a nil capture alongside the error, got %+v", got)
	}
}

func TestCaptureOwnerMustBeUnambiguous(t *testing.T) {
	owner := metav1.OwnerReference{APIVersion: "gameplane.local/v1alpha1", Kind: "GameServer", Name: "arena", UID: "current"}
	nc := &NetworkCapture{ObjectMeta: metav1.ObjectMeta{Namespace: "games", Name: "cap", UID: "capture", OwnerReferences: []metav1.OwnerReference{owner}}}
	nc.Spec.ServerRef.Name = "arena"
	if !CaptureOwnedBy(nc, "games", "arena", "current") {
		t.Fatal("valid owner was rejected")
	}
	for _, bad := range []metav1.OwnerReference{
		owner,
		{APIVersion: owner.APIVersion, Kind: owner.Kind, Name: owner.Name, UID: "previous"},
		{APIVersion: owner.APIVersion, Kind: owner.Kind, Name: "other", UID: owner.UID},
		{APIVersion: "other/v1", Kind: owner.Kind, Name: owner.Name, UID: owner.UID},
		{APIVersion: "v1", Kind: "Secret", Name: "other", UID: "other"},
	} {
		nc.OwnerReferences = []metav1.OwnerReference{owner, bad}
		if CaptureOwnedBy(nc, "games", "arena", "current") {
			t.Errorf("conflicting owner accepted: %+v", bad)
		}
	}
	nc.OwnerReferences = []metav1.OwnerReference{owner}
	if CaptureOwnedBy(nc, "another", "arena", "current") || CaptureOwnedBy(nc, "games", "arena", "") {
		t.Fatal("capture crossed namespace or missing server UID")
	}
}

func TestStopCaptureRejectsRetargetingBetweenRetries(t *testing.T) {
	for _, change := range []string{"server", "owner", "backend", "deleting", "revoked"} {
		t.Run(change, func(t *testing.T) {
			dyn := newCaptureFake()
			c := &Client{Dynamic: dyn}
			capture, err := createTestCapture(t, dyn)
			if err != nil {
				t.Fatal(err)
			}
			var writes int
			dyn.PrependReactor("patch", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
				writes++
				return true, nil, apierrors.NewConflict(GVRNetworkCapture.GroupResource(), "cap-test", nil)
			})
			dyn.PrependReactor("get", "networkcaptures", func(k8stesting.Action) (bool, runtime.Object, error) {
				if writes == 0 {
					return false, nil, nil
				}
				current := *capture
				switch change {
				case "server":
					current.Spec.ServerRef.Name = "replacement"
				case "owner":
					current.OwnerReferences = []metav1.OwnerReference{{Kind: "GameServer", UID: "stale"}}
				case "backend":
					current.Annotations = map[string]string{NodeCaptureNamespaceAnnotation: "diagnostics"}
				case "deleting":
					now := metav1.Now()
					current.DeletionTimestamp = &now
				}
				obj, err := runtime.DefaultUnstructuredConverter.ToUnstructured(&current)
				return true, &unstructured.Unstructured{Object: obj}, err
			})
			check := func() error {
				if change == "revoked" && writes > 0 {
					return errors.New("capture authority withdrawn")
				}
				return nil
			}
			if _, err := c.StopReviewedCapture(t.Context(), capture, check); err == nil || writes != 1 {
				t.Fatalf("retargeted stop was retried: writes=%d err=%v", writes, err)
			}
		})
	}
}
