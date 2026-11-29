package controller

import (
	"context"
	"fmt"

	v1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const recoveryDataRevisionAnnotation = "gameplane.local/recovery-data-revision"

// Restore and wipe can replace the world's contents without replacing its PVC.
// Stamp the stopped Pod template before admitting their writer. A subsequent
// game inherits the stamp; an old Pod or delayed status patch cannot acquire it.
func stampRecoveryDataRevision(ctx context.Context, c client.Client, reader client.Reader, gs *v1.GameServer, guardKey, guard string) error {
	var ss appsv1.StatefulSet
	if err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		return err
	}
	if guard == "" || ss.Annotations[guardKey] != guard || !metav1.IsControlledBy(&ss, gs) || !ss.DeletionTimestamp.IsZero() ||
		ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 || ss.Status.Replicas != 0 {
		return fmt.Errorf("cannot record a data change without the stopped, fenced GameServer workload")
	}
	revision := guardKey + "/" + guard
	if ss.Spec.Template.Annotations[recoveryDataRevisionAnnotation] == revision {
		return nil
	}
	if ss.Spec.Template.Annotations == nil {
		ss.Spec.Template.Annotations = map[string]string{}
	}
	ss.Spec.Template.Annotations[recoveryDataRevisionAnnotation] = revision
	return c.Update(ctx, &ss)
}

func gameImage(spec *corev1.PodSpec) string {
	for _, c := range spec.Containers {
		if c.Name == "game" {
			return c.Image
		}
	}
	return ""
}

// Read the ordinal that owns the data, even when its image differs from a
// pending StatefulSet rollout. A configured digest and a CRI imageID can
// refer to different objects (image index, platform manifest or config).
func observedGameImage(ctx context.Context, reader client.Reader, gs *v1.GameServer, ss *appsv1.StatefulSet) (*v1.ObservedGameImage, string, error) {
	if ss.UID == "" || !metav1.IsControlledBy(ss, gs) {
		return nil, "", nil
	}
	key := client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}
	var pod corev1.Pod
	podErr := reader.Get(ctx, key, &pod)
	if podErr != nil && !apierrors.IsNotFound(podErr) {
		return nil, "", podErr
	}
	previous := gs.Status.LastGameImage
	if apierrors.IsNotFound(podErr) && (previous == nil || previous.WorkloadUID != string(ss.UID) ||
		previous.DataRevision != ss.Spec.Template.Annotations[recoveryDataRevisionAnnotation]) {
		return nil, "", nil
	}
	if podErr == nil && (!metav1.IsControlledBy(&pod, ss) || pod.UID == "") {
		return nil, "", nil
	}
	key.Name = gs.Name + "-data"
	var claim corev1.PersistentVolumeClaim
	if err := reader.Get(ctx, key, &claim); err != nil {
		return nil, "", client.IgnoreNotFound(err)
	}
	if claim.UID == "" || !claim.DeletionTimestamp.IsZero() {
		return nil, "", nil
	}
	if apierrors.IsNotFound(podErr) {
		if previous.ClaimUID == string(claim.UID) {
			return previous, "", nil
		}
		return nil, "", nil
	}
	image, live := podGameImage(&pod, ss, claim.Name, string(claim.UID))
	return image, live, nil
}

func podGameImage(pod *corev1.Pod, ss *appsv1.StatefulSet, claimName, claimUID string) (*v1.ObservedGameImage, string) {
	revision := ss.Spec.Template.Annotations[recoveryDataRevisionAnnotation]
	if pod.Annotations[recoveryDataRevisionAnnotation] != revision {
		return nil, ""
	}
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == "game" && (status.State.Running != nil || status.State.Terminated != nil) {
			for _, volume := range pod.Spec.Volumes {
				if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == claimName {
					image := gameImage(&pod.Spec)
					var running string
					if status.State.Running != nil && pod.DeletionTimestamp.IsZero() {
						running = image
					}
					if status.ImageID == "" || status.ContainerID == "" {
						return nil, running
					}
					observation := &v1.ObservedGameImage{WorkloadUID: string(ss.UID), PodUID: string(pod.UID),
						ClaimUID: claimUID, Image: image, ImageID: status.ImageID, DataRevision: revision}
					return observation, running
				}
			}
		}
	}
	return nil, ""
}

func recoveryImage(ctx context.Context, reader client.Reader, gs *v1.GameServer, ss *appsv1.StatefulSet, selected string, capture bool) (*v1.RecoveryRuntimeIdentity, error) {
	observed, live, err := observedGameImage(ctx, reader, gs, ss)
	if err != nil {
		return nil, err
	}
	if capture {
		// Never label an unobserved writer with the image selected for the next start.
		if observed == nil {
			return &v1.RecoveryRuntimeIdentity{}, nil
		}
		return &v1.RecoveryRuntimeIdentity{Image: observed.Image, ImageID: observed.ImageID}, nil
	}
	target := &v1.RecoveryRuntimeIdentity{Image: selected}
	if frozen := gameImage(&ss.Spec.Template.Spec); frozen != "" && frozen != selected {
		return nil, fmt.Errorf("target StatefulSet game image %q has not reconciled to %q", frozen, selected)
	}
	// A stopped workload may pull a different platform image even under the
	// same index on a new node. Only a live game Pod supplies a target CRI ID.
	if live != "" && live != selected {
		return nil, fmt.Errorf("target running game image %q has not reconciled to %q", live, selected)
	}
	if live != "" && observed != nil {
		target.ImageID = observed.ImageID
	}
	return target, nil
}
