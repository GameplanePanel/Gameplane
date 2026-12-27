package controller

import (
	"testing"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCaptureRequiresOneBoundOwnerAfterSubmission(t *testing.T) {
	gs := stopTestServer("")
	nc := stopTestCapture("run", gp.CapturePhasePending, false)
	if !captureOwnerMatches(nc, gs) || captureOwnerUID(nc.OwnerReferences, gs.Name) != string(gs.UID) {
		t.Fatal("API's ordinary GameServer owner was rejected")
	}
	for _, change := range []func(*gp.NetworkCapture){
		func(o *gp.NetworkCapture) { o.OwnerReferences[0].UID = "old" },
		func(o *gp.NetworkCapture) { o.OwnerReferences[0].APIVersion = "other/v1" },
		func(o *gp.NetworkCapture) { o.OwnerReferences[0].Kind = "Backup" },
		func(o *gp.NetworkCapture) { o.OwnerReferences[0].Name = "other" },
		func(o *gp.NetworkCapture) { o.OwnerReferences = append(o.OwnerReferences, o.OwnerReferences[0]) },
		func(o *gp.NetworkCapture) { o.Namespace = "sibling" },
		func(o *gp.NetworkCapture) { o.Spec.ServerRef.Name = "other" },
		func(o *gp.NetworkCapture) { o.UID = "" },
	} {
		other := nc.DeepCopy()
		change(other)
		if captureOwnerMatches(other, gs) || canBindCapture(other, gs) {
			t.Fatalf("unverified owner accepted: %+v", other.ObjectMeta)
		}
	}
	if captureOwnerUID(append(nc.OwnerReferences, nc.OwnerReferences[0]), gs.Name) != "" {
		t.Fatal("selected one of multiple owners")
	}

	nc.OwnerReferences = nil
	for _, flags := range []map[string]string{
		{captureBackendAnnotation: "server"}, {captureBackendAnnotation: ""},
		{capturePodUIDAnnotation: "prior-pod"}, {nodeCaptureNamespaceAnnotation: "diagnostics"},
	} {
		nc.Annotations = flags
		if canBindCapture(nc, gs) {
			t.Fatalf("rebound an earlier or pinned capture: %v", flags)
		}
	}
	nc.Annotations = nil
	nc.Status.Phase = gp.CapturePhaseRunning
	if canBindCapture(nc, gs) {
		t.Fatal("adopted a running capture")
	}
	nc.Status.Phase = ""
	if !canBindCapture(nc, gs) || captureOwnerMatches(nc, gs) {
		t.Fatal("direct creation must be adoptable but not yet authoritative")
	}
	r := nodeReconcilerFixture(t, nc, gs)
	if err := r.ensureOwnerReference(t.Context(), nc, gs); err != nil || !captureOwnerMatches(nc, gs) {
		t.Fatalf("first reconciliation did not persist its owner: %v", err)
	}
}

func boundCaptureWorkload(gs *gp.GameServer) (*appsv1.StatefulSet, *corev1.Pod) {
	set := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: gs.Name, UID: "set",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: gs.Name + "-0", UID: "pod",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(set, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}}}
	return set, pod
}

func TestCaptureChecksPodAndSetOwnershipAndFreshTarget(t *testing.T) {
	ctx := t.Context()
	gs := stopTestServer("")
	gs.Spec.Capture = &gp.CaptureConfiguration{Enabled: true}
	nc := stopTestCapture("run", gp.CapturePhasePending, false)
	set, pod := boundCaptureWorkload(gs)
	nc.Annotations = map[string]string{captureBackendAnnotation: "server", capturePodUIDAnnotation: string(pod.UID)}
	r := nodeReconcilerFixture(t, nc, gs, set, pod)
	r.RestrictedWorkloads = false
	if err := r.Get(ctx, client.ObjectKeyFromObject(nc), nc); err != nil {
		t.Fatal(err)
	}
	if err := r.checkCaptureStart(ctx, nc, gs, false); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*appsv1.StatefulSet, *corev1.Pod){
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.OwnerReferences[0].Kind = "Job" },
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.OwnerReferences[0].APIVersion = "fake/v1" },
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.OwnerReferences[0].Name = "foreign" },
		func(_ *appsv1.StatefulSet, p *corev1.Pod) {
			p.OwnerReferences = append(p.OwnerReferences, p.OwnerReferences[0])
		},
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.Spec.HostNetwork = true },
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.DeletionTimestamp = ptrTo(metav1.Now()) },
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.Namespace = "foreign" },
		func(_ *appsv1.StatefulSet, p *corev1.Pod) { p.UID = "" },
		func(s *appsv1.StatefulSet, _ *corev1.Pod) { s.OwnerReferences[0].Name = "foreign" },
		func(s *appsv1.StatefulSet, _ *corev1.Pod) {
			s.OwnerReferences = append(s.OwnerReferences, s.OwnerReferences[0])
		},
	} {
		s, p := set.DeepCopy(), pod.DeepCopy()
		change(s, p)
		if ok, err := capturePodOwnedBy(ctx, nodeReconcilerFixture(t, s).Client, gs, p); err != nil || ok {
			t.Fatalf("unverified workload accepted: %v, %v / %v", err, s.ObjectMeta, p.ObjectMeta)
		}
	}
	for _, changed := range []client.Object{pod, gs, nc} {
		var fresh client.Object
		switch obj := changed.(type) {
		case *corev1.Pod:
			current := obj.DeepCopy()
			current.Annotations = map[string]string{workloadSecurityLabel: "restricted"}
			fresh = current
		case *gp.GameServer:
			server := obj.DeepCopy()
			server.Spec.Capture.Enabled = false
			fresh = server
		case *gp.NetworkCapture:
			request := obj.DeepCopy()
			request.Annotations[stopRequestedAnnotation] = "now"
			fresh = request
		}
		original := changed.DeepCopyObject().(client.Object)
		if err := r.Get(ctx, client.ObjectKeyFromObject(changed), original); err != nil {
			t.Fatal(err)
		}
		fresh.SetResourceVersion(original.GetResourceVersion())
		if err := r.Update(ctx, fresh); err != nil {
			t.Fatal(err)
		}
		if err := r.checkCaptureStart(ctx, nc, gs, false); !apierrors.IsConflict(err) {
			t.Fatalf("target changed during status read (%T): %v", changed, err)
		}
		if _, ok := changed.(*gp.NetworkCapture); ok {
			continue
		}
		original.SetResourceVersion(fresh.GetResourceVersion())
		if err := r.Update(ctx, original); err != nil {
			t.Fatal(err)
		}
		if err := r.checkCaptureStart(ctx, nc, gs, false); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCaptureStatusCannotClearReplacementLock(t *testing.T) {
	ctx := t.Context()
	for _, sameName := range []bool{false, true} {
		gs := stopTestServer("other")
		nc := stopTestCapture("run", gp.CapturePhaseRunning, false)
		live := nc.DeepCopy()
		if sameName {
			gs.Status.Capture.ActiveCapture = ptrTo(nc.Name)
			live.UID = "replacement"
		}
		r := nodeReconcilerFixture(t, gs, live)
		if err := r.Get(ctx, client.ObjectKeyFromObject(live), live); err != nil {
			t.Fatal(err)
		}
		nc.ResourceVersion = live.ResourceVersion
		before := *gs.Status.Capture.ActiveCapture
		err := r.patchGameServerActiveCapture(ctx, gs, nc, ptrTo(metav1.Now()))
		if sameName && !apierrors.IsConflict(err) || !sameName && err != nil {
			t.Fatalf("wrong lock result: %v", err)
		}
		if err := r.Get(ctx, client.ObjectKeyFromObject(gs), gs); err != nil {
			t.Fatal(err)
		}
		if gs.Status.Capture.ActiveCapture == nil || *gs.Status.Capture.ActiveCapture != before || gs.Status.Capture.LastCaptureTime != nil {
			t.Fatalf("another capture lost its lock: %+v", gs.Status.Capture)
		}
	}
}

func TestCaptureDisableStopsEvenBeforeStopAnnotation(t *testing.T) {
	ctx := t.Context()
	gs := stopTestServer("run")
	nc := stopTestCapture("run", gp.CapturePhaseRunning, false)
	r := nodeReconcilerFixture(t, gs, nc)
	r.RestrictedWorkloads = false
	sidecar := &stopRecordingSidecar{known: true}
	r.SidecarClient = sidecar
	key := client.ObjectKeyFromObject(nc)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(ctx, key, nc); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(ctx, client.ObjectKeyFromObject(gs), gs); err != nil {
		t.Fatal(err)
	}
	if len(sidecar.stopCalls) != 1 || nc.Status.Phase != gp.CapturePhaseCompleted || gs.Status.Capture.ActiveCapture != nil {
		t.Fatalf("stop missed: %v %+v", sidecar.stopCalls, nc.Status)
	}
}
