package kube

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

// ServerPod returns the live game pod only after both controller UIDs match.
func (k *Client) ServerPod(ctx context.Context, ns, name string, uid types.UID) (*corev1.Pod, error) {
	_, pod, err := k.ServerWorkload(ctx, ns, name, uid)
	return pod, err
}

// ServerWorkload verifies each link before following it. While a server is
// starting, its verified StatefulSet can have events before the pod exists.
// The first result remains usable in that case, even on a pod lookup error.
func (k *Client) ServerWorkload(ctx context.Context, ns, name string, uid types.UID) (*appsv1.StatefulSet, *corev1.Pod, error) {
	unavailable := func() error {
		return apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, name+"-0")
	}
	if k == nil || k.Typed == nil || ns == "" || name == "" || uid == "" {
		return nil, nil, unavailable()
	}
	owned := func(obj metav1.Object, child, api, kind string, id types.UID) bool {
		owner := metav1.GetControllerOf(obj)
		return obj.GetName() == child && obj.GetNamespace() == ns && obj.GetUID() != "" &&
			obj.GetDeletionTimestamp() == nil && len(obj.GetOwnerReferences()) == 1 &&
			owner != nil && owner.APIVersion == api && owner.Kind == kind && owner.Name == name && owner.UID == id
	}
	ss, err := k.Typed.AppsV1().StatefulSets(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, nil, fmt.Errorf("get stream statefulset: %w", err)
	}
	if ss == nil || !owned(ss, name, "gameplane.local/v1alpha1", "GameServer", uid) {
		return nil, nil, unavailable()
	}
	pod, err := k.Typed.CoreV1().Pods(ns).Get(ctx, name+"-0", metav1.GetOptions{})
	if err != nil {
		return ss, nil, fmt.Errorf("get stream pod: %w", err)
	}
	if pod == nil || !owned(pod, name+"-0", "apps/v1", "StatefulSet", ss.UID) {
		return ss, nil, unavailable()
	}
	return ss, pod, nil
}
