package kube

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// ServerPod returns the live game pod only after both controller UIDs match.
func (k *Client) ServerPod(ctx context.Context, ns, name string, uid types.UID) (*corev1.Pod, error) {
	ss, err := k.Typed.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get stream statefulset: %w", err)
	}
	pod, err := k.Typed.CoreV1().Pods(ns).Get(ctx, name+"-0", metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("get stream pod: %w", err)
	}
	owns := func(obj metav1.Object, api, kind string, id types.UID) bool {
		owner := metav1.GetControllerOf(obj)
		return id != "" && owner != nil && owner.APIVersion == api && owner.Kind == kind && owner.Name == name && owner.UID == id
	}
	if pod.UID == "" || pod.DeletionTimestamp != nil || ss.DeletionTimestamp != nil || !owns(ss, "gameplane.local/v1alpha1", "GameServer", uid) || !owns(pod, "apps/v1", "StatefulSet", ss.UID) {
		return nil, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name+"-0")
	}
	return pod, nil
}
