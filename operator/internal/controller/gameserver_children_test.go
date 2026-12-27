package controller

import (
	"errors"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func serverTestOwner(gs *gp.GameServer) []metav1.OwnerReference {
	return []metav1.OwnerReference{*metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))}
}

func workloadTestOwner(gs *gp.GameServer) []metav1.OwnerReference {
	return []metav1.OwnerReference{*metav1.NewControllerRef(wipeStoppedSet(gs), appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}
}

func TestStatefulSetAndDataClaimRejectAmbiguousOwner(t *testing.T) {
	for _, state := range []string{"orphan", "passive", "predecessor", "kind", "group", "name", "shared", "terminating"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			r, gs, tmpl := revisionFixture(t)
			ss := wipeStoppedSet(gs)
			*ss.Spec.Replicas = 1
			switch state {
			case "orphan":
				ss.OwnerReferences = nil
			case "passive":
				ss.OwnerReferences[0].Controller = nil
			case "predecessor":
				ss.OwnerReferences[0].UID = "old"
			case "kind":
				ss.OwnerReferences[0].Kind = "GameTemplate"
			case "group":
				ss.OwnerReferences[0].APIVersion = "other.io/v1"
			case "name":
				ss.OwnerReferences[0].Name = "neighbor"
			case "shared":
				ss.OwnerReferences = append(ss.OwnerReferences, metav1.OwnerReference{UID: "other"})
			case "terminating":
				ss.Finalizers = []string{"example.org/hold"}
			}
			if err := r.Create(ctx, ss); err != nil {
				t.Fatal(err)
			}
			if state == "terminating" {
				if err := r.Delete(ctx, ss); err != nil {
					t.Fatal(err)
				}
				if err := r.Get(ctx, client.ObjectKeyFromObject(gs), ss); err != nil {
					t.Fatal(err)
				}
			}
			before := ss.ResourceVersion
			for _, replicas := range []int32{0, 1} {
				if err := r.reconcileStatefulSet(ctx, gs, tmpl, nil, &materializedConfig{}, replicas); err == nil {
					t.Errorf("allowed replicas=%d on ambiguous workload", replicas)
				}
			}
			if err := r.Get(ctx, client.ObjectKeyFromObject(gs), ss); err != nil || ss.ResourceVersion != before || *ss.Spec.Replicas != 1 {
				t.Fatalf("changed an untrusted workload: %v, version %q -> %q", err, before, ss.ResourceVersion)
			}
			pvc := &corev1.PersistentVolumeClaim{ObjectMeta: *ss.ObjectMeta.DeepCopy()}
			pvc.Name = gs.Name + "-data"
			pvc.Annotations = map[string]string{dataClaimReattachAnnotation: gs.Name}
			adopt, err := dataClaimAdoption(gs, pvc)
			if state == "orphan" {
				if !adopt || err != nil {
					t.Errorf("explicit reattachment denied: %v", err)
				}
			} else if adopt || !errors.Is(err, errDataClaimNotOwned) {
				t.Errorf("reattachment bypassed existing owner or deletion: %v", err)
			}
		})
	}
}

func TestServerChildrenRefuseUnownedServicesAndStorage(t *testing.T) {
	ctx := t.Context()
	r, gs, tmpl := revisionFixture(t)
	tmpl.Spec.Storage.Extra = []gp.ExtraVolumeSpec{{Name: "world", MountPath: "/world"}}
	custom := mcCustomTemplate()
	version, err := resolveVersion(customServer("1.7.10", "forge"), custom)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		obj  client.Object
		run  func() error
	}{
		{gs.Name, &corev1.Service{}, func() error { return r.reconcileService(ctx, gs, tmpl, false) }},
		{gs.Name + "-agent", &corev1.Service{}, func() error { return r.reconcileAgentService(ctx, gs) }},
		{extraPVCName(gs, "world"), &corev1.PersistentVolumeClaim{}, func() error { return r.reconcileExtraPVCs(ctx, gs, tmpl) }},
		{modPVCNameFor(gs, custom, version), &corev1.PersistentVolumeClaim{}, func() error { return r.reconcileModPVC(ctx, gs, custom, version) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.obj.SetName(tc.name)
			tc.obj.SetNamespace(gs.Namespace)
			if err := r.Create(ctx, tc.obj); err != nil {
				t.Fatal(err)
			}
			before := tc.obj.GetResourceVersion()
			if err := tc.run(); err == nil {
				t.Fatal("adopted a name collision")
			}
			if err := r.Get(ctx, client.ObjectKeyFromObject(tc.obj), tc.obj); err != nil || tc.obj.GetResourceVersion() != before {
				t.Fatalf("modified an orphan: %v", err)
			}
		})
	}
}

func TestServiceEventsRequireTheCurrentOwnedService(t *testing.T) {
	ctx := t.Context()
	r, gs, _ := revisionFixture(t)
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: gs.Name, UID: "service", OwnerReferences: serverTestOwner(gs)}}
	if err := r.Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"current", "previous", "no-uid", "namespace"} {
		ref := corev1.ObjectReference{Kind: "Service", Name: gs.Name, Namespace: gs.Namespace, UID: svc.UID}
		switch name {
		case "previous":
			ref.UID = "old"
		case "no-uid":
			ref.UID = ""
		case "namespace":
			ref.Namespace = "elsewhere"
		}
		if err := r.Create(ctx, &corev1.Event{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: name}, InvolvedObject: ref}); err != nil {
			t.Fatal(err)
		}
	}
	var events []corev1.Event
	if err := r.listServiceEvents(ctx, gs, &events); err != nil || len(events) != 1 || events[0].Name != "current" {
		t.Fatalf("unexpected current events: %v, %v", events, err)
	}
	svc.OwnerReferences[0].UID = "old-server"
	if err := r.Update(ctx, svc); err != nil {
		t.Fatal(err)
	}
	if err := r.listServiceEvents(ctx, gs, &events); err != nil || len(events) != 0 {
		t.Fatalf("foreign service disclosed events: %v, %v", events, err)
	}
}
