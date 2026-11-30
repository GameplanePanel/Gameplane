package controller

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestRecoveryImageSurvivesStopAndDistinguishesNextWriter(t *testing.T) {
	c, gs, _, _ := recoveryFixture(t)
	ctx := t.Context()
	var ss appsv1.StatefulSet
	if err := c.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		t.Fatal(err)
	}
	const oldImage, newImage = "game:old", "game:next"
	ss.Spec.Template.Spec.Containers[0].Image = oldImage
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace, UID: "source-pod",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(&ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Spec: ss.Spec.Template.Spec,
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ImageID: "containerd://first", ContainerID: "containerd://writer",
			State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
	}
	if err := c.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	seen, live, err := observedGameImage(ctx, c, gs, &ss)
	if err != nil || live != oldImage || seen == nil || seen.PodUID != string(pod.UID) || seen.ImageID != "containerd://first" {
		t.Fatalf("live writer = %+v, live=%v, err=%v", seen, live, err)
	}
	gs.Status.LastGameImage = seen
	ss.Spec.Template.Spec.Containers[0].Image = newImage
	if _, err := recoveryImage(ctx, c, gs, &ss, newImage, false); err == nil {
		t.Fatal("restore accepted a running game that still used the previous image")
	}
	pod.Status.ContainerStatuses[0].ImageID = ""
	if err := c.Status().Update(ctx, pod); err != nil {
		t.Fatal(err)
	}
	if _, err := recoveryImage(ctx, c, gs, &ss, newImage, false); err == nil {
		t.Fatal("missing CRI image ID hid a running game's previous image")
	}
	if err := c.Delete(ctx, pod); err != nil {
		t.Fatal(err)
	}
	captured, err := recoveryImage(ctx, c, gs, &ss, newImage, true)
	if err != nil || captured.Image != oldImage || captured.ImageID != seen.ImageID {
		t.Fatalf("stopped capture = %+v, err=%v", captured, err)
	}
	selected, err := recoveryImage(ctx, c, gs, &ss, newImage, false)
	if err != nil || selected.Image != newImage || selected.ImageID != "" {
		t.Fatalf("stopped restore = %+v, err=%v", selected, err)
	}
	gs.Status.LastGameImage.ClaimUID = "previous-primary"
	unobserved, err := recoveryImage(ctx, c, gs, &ss, newImage, true)
	if err != nil || unobserved.Image != "" || unobserved.ImageID != "" {
		t.Fatalf("replaced primary used previous writer = %+v, err=%v", unobserved, err)
	}
}

func TestInPlaceRecoveryInvalidatesStoppedGameWriter(t *testing.T) {
	for _, guardKey := range []string{restoreGuardAnnotation, wipeGuardAnnotation} {
		t.Run(guardKey, func(t *testing.T) {
			c, gs, _, _ := recoveryFixture(t)
			ctx := t.Context()
			var ss appsv1.StatefulSet
			key := client.ObjectKeyFromObject(gs)
			if err := c.Get(ctx, key, &ss); err != nil {
				t.Fatal(err)
			}
			const guard = "operation-1"
			ss.Annotations = map[string]string{guardKey: guard}
			ss.Spec.Template.Spec.Containers[0].Image = "game:old"
			if err := c.Update(ctx, &ss); err != nil {
				t.Fatal(err)
			}
			if err := stampRecoveryDataRevision(ctx, c, c, gs, guardKey, guard); err == nil {
				t.Fatal("running workload allowed data invalidation")
			}
			const claimUID = "game-data-uid"
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{UID: "old-pod"}, Spec: ss.Spec.Template.Spec,
				Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ImageID: "first", ContainerID: "writer",
					State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
			}
			gs.Status.LastGameImage, _ = podGameImage(pod, &ss, gs.Name+"-data", claimUID)
			*ss.Spec.Replicas = 0
			if err := c.Update(ctx, &ss); err != nil {
				t.Fatal(err)
			}
			if err := stampRecoveryDataRevision(ctx, c, c, gs, guardKey, "other"); err == nil {
				t.Fatal("different operation changed the data revision")
			}
			if err := stampRecoveryDataRevision(ctx, c, c, gs, guardKey, guard); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, key, &ss); err != nil {
				t.Fatal(err)
			}
			version := ss.ResourceVersion
			if err := stampRecoveryDataRevision(ctx, c, c, gs, guardKey, guard); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, key, &ss); err != nil || version != ss.ResourceVersion {
				t.Fatalf("retry modified the template: %v", err)
			}
			if cached, _, err := observedGameImage(ctx, c, gs, &ss); err != nil || cached != nil {
				t.Fatalf("reused writer for previous data: %+v, %v", cached, err)
			}
			if old, _ := podGameImage(pod, &ss, gs.Name+"-data", claimUID); old != nil {
				t.Fatalf("old Pod supplied the writer for replaced data: %+v", old)
			}
			pod.UID = "successor"
			pod.Annotations = ss.Spec.Template.Annotations
			next, live := podGameImage(pod, &ss, gs.Name+"-data", claimUID)
			if live != "game:old" || next == nil || next.DataRevision == "" {
				t.Fatal("successor did not establish its writer")
			}
			gs.Status.LastGameImage = next
			if cached, _, err := observedGameImage(ctx, c, gs, &ss); err != nil || cached != next {
				t.Fatalf("lost stopped successor's writer: %+v, %v", cached, err)
			}
		})
	}
}
