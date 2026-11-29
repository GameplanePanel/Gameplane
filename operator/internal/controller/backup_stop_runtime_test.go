package controller

import (
	"errors"
	"strings"
	"testing"
	"time"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestStoppedBackupTracksWriterThroughDrain(t *testing.T) {
	pin := "wrapper@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, image, wantImage, wantID string
	}{
		{"container restarted", "wrapper:latest", "", ""},
		{"graceful stop sees replacement", "wrapper:latest", "", ""},
		{"final container observed", "wrapper:latest", "wrapper:latest", "cri://original"},
		{"disappeared under mutable tag", "wrapper:latest", "", ""},
		{"disappeared under immutable reference", pin, pin, ""},
		{"older stop record", pin, pin, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			c, gs, b, _ := recoveryFixture(t)
			r := &BackupReconciler{Client: c, APIReader: c, Scheme: c.Scheme()}
			b.Annotations[backupPreparationDeadlineAnnotation] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
			op := lifecycleOperation{lifecycleIdentity: backupLifecycleIdentity(gs, b, false)}
			gs.Annotations[lifecycleOperationAnnotation] = lifecycleOperationJSON(op)
			if err := c.Update(ctx, gs); err != nil {
				t.Fatal(err)
			}
			var ss appsv1.StatefulSet
			if err := c.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
				t.Fatal(err)
			}
			ss.Spec.Template.Spec.Containers[0].Image = tc.image
			if err := c.Update(ctx, &ss); err != nil {
				t.Fatal(err)
			}
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace, UID: "game-ordinal",
					OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(&ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
				Spec: ss.Spec.Template.Spec, Status: corev1.PodStatus{Phase: corev1.PodRunning,
					ContainerStatuses: []corev1.ContainerStatus{{Name: "game", ImageID: "cri://original", ContainerID: "cri://game-1", RestartCount: 2,
						State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}}}}},
			}
			if err := c.Create(ctx, pod); err != nil {
				t.Fatal(err)
			}
			if ok, err := r.prepareStoppedBackup(ctx, b, gs); ok || err != nil {
				t.Fatalf("admission = %t, %v", ok, err)
			}
			op, _, err := lifecycleOwner(gs)
			if err != nil || op.StoppedBackup.GameContainerID != "cri://game-1" || op.StoppedBackup.GameRestartCount == nil || *op.StoppedBackup.GameRestartCount != 2 {
				t.Fatalf("missing admission identity: %+v, %v", op.StoppedBackup, err)
			}
			status := &pod.Status.ContainerStatuses[0]
			switch tc.name {
			case "container restarted", "graceful stop sees replacement":
				status.ContainerID, status.ImageID = "cri://game-2", "cri://different-image"
				status.RestartCount++
				if err := c.Status().Update(ctx, pod); err != nil {
					t.Fatal(err)
				}
				if tc.name == "graceful stop sees replacement" {
					stopper := &recoveryStopper{}
					gr := &GameServerReconciler{Client: c, APIReader: c, Scheme: c.Scheme(), AgentClient: stopper}
					if replicas, _, err := gr.continueBackupStop(ctx, gs, &v1.GameTemplate{}, op); err != nil || replicas != 0 || stopper.calls != 0 {
						t.Fatalf("replacement received graceful stop: replicas=%d calls=%d err=%v", replicas, stopper.calls, err)
					}
					if err := c.Delete(ctx, pod); err != nil {
						t.Fatal(err)
					}
				}
				if ready, err := r.prepareStoppedBackup(ctx, b, gs); ready || !errors.Is(err, errBackupSourceChanged) {
					t.Fatalf("restarted writer was accepted: %t, %v", ready, err)
				}
				if err := c.Delete(ctx, pod); client.IgnoreNotFound(err) != nil {
					t.Fatal(err)
				}
				*ss.Spec.Replicas = 0
				if err := c.Update(ctx, &ss); err != nil {
					t.Fatal(err)
				}
				if ready, err := stoppedBackupCleanup(ctx, c, c, gs, op.StoppedBackup); !ready || err != nil {
					t.Fatalf("rejected capture did not release after drain: %t, %v", ready, err)
				}
				return
			case "older stop record":
				op.StoppedBackup.GameContainerID, op.StoppedBackup.GameRestartCount = "", nil
				replaced := pod.DeepCopy()
				replaced.Status.ContainerStatuses[0].ImageID = "cri://replacement"
				if !op.StoppedBackup.writerChanged(replaced) {
					t.Fatal("an older stop record accepted a different observed image")
				}
				gs.Annotations[lifecycleOperationAnnotation] = lifecycleOperationJSON(op)
				if err := c.Update(ctx, gs); err != nil {
					t.Fatal(err)
				}
			}
			*ss.Spec.Replicas = 0
			if err := c.Update(ctx, &ss); err != nil {
				t.Fatal(err)
			}
			if tc.name == "final container observed" {
				status.State = corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: status.ContainerID}}
				pod.Status.Phase = corev1.PodSucceeded
				if err := c.Status().Update(ctx, pod); err != nil {
					t.Fatal(err)
				}
				if ready, err := r.prepareStoppedBackup(ctx, b, gs); ready || err != nil {
					t.Fatalf("terminal observation = %t, %v", ready, err)
				}
			}
			if err := c.Delete(ctx, pod); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, client.ObjectKeyFromObject(gs), gs); err != nil {
				t.Fatal(err)
			}
			if ready, err := r.prepareStoppedBackup(ctx, b, gs); !ready || err != nil {
				t.Fatalf("drain = %t, %v", ready, err)
			}
			op, _, err = lifecycleOwner(gs)
			runtime := op.StoppedBackup.Runtime
			if err != nil || runtime == nil || runtime.Image != tc.wantImage || runtime.ImageID != tc.wantID {
				t.Fatalf("drained writer = %+v, %v", runtime, err)
			}
		})
	}
}
