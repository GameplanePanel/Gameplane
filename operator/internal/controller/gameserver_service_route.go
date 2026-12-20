package controller

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func (r *GameServerReconciler) sentinelListenersReady(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) (bool, string, error) {
	pods, detail, err := r.serviceRoutePods(ctx, gs, tmpl, sentinelValue)
	return len(pods) > 0, detail, err
}

func (r *GameServerReconciler) sentinelRouteReady(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) (bool, error) {
	return r.advertisedRouteReady(ctx, gs, tmpl, sentinelValue)
}

func (r *GameServerReconciler) gameRouteReady(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) (bool, error) {
	return r.advertisedRouteReady(ctx, gs, tmpl, "gameplane-game")
}

func serviceRouteSelector(gs *gameplanev1alpha1.GameServer, target string) map[string]string {
	return map[string]string{sentinelLabel: target, "app.kubernetes.io/instance": gs.Name}
}

func gameServiceType(gs *gameplanev1alpha1.GameServer) corev1.ServiceType {
	switch gs.Spec.Networking.Expose {
	case "NodePort":
		return corev1.ServiceTypeNodePort
	case "LoadBalancer":
		return corev1.ServiceTypeLoadBalancer
	default:
		return corev1.ServiceTypeClusterIP
	}
}

// Use the live API reader throughout. During selector changes the Service and
// its EndpointSlices can disagree, and a slice can still refer to a deleted Pod.
func (r *GameServerReconciler) advertisedRouteReady(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, target string) (bool, error) {
	reader := r.hostportReader()
	var service corev1.Service
	if err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &service); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if service.Spec.Type != gameServiceType(gs) || service.UID == "" || !hasSoleController(&service, gs, "GameServer") || !service.DeletionTimestamp.IsZero() || service.Spec.PublishNotReadyAddresses ||
		service.Spec.ClusterIP == "" || service.Spec.ClusterIP == corev1.ClusterIPNone || len(service.Spec.IPFamilies) == 0 || !maps.Equal(service.Spec.Selector, serviceRouteSelector(gs, target)) {
		return false, nil
	}
	wantedPorts := svcPortsFromTemplate(tmpl, gs)
	if !serviceRoutePortsMatch(service.Spec.Ports, wantedPorts) {
		return false, nil
	}
	pods, _, err := r.serviceRoutePods(ctx, gs, tmpl, target)
	if err != nil || len(pods) == 0 {
		return false, err
	}
	var list discoveryv1.EndpointSliceList
	if err := reader.List(ctx, &list, client.InNamespace(gs.Namespace), client.MatchingLabels{discoveryv1.LabelServiceName: service.Name}); err != nil {
		return false, err
	}
	seen := map[corev1.IPFamily]bool{}
	for i := range list.Items {
		slice := &list.Items[i]
		family := corev1.IPFamily(slice.AddressType)
		ref := metav1.GetControllerOf(slice)
		if !slices.Contains(service.Spec.IPFamilies, family) || !slice.DeletionTimestamp.IsZero() ||
			ref == nil || len(slice.OwnerReferences) != 1 || ref.APIVersion != "v1" || ref.Kind != "Service" ||
			ref.Name != service.Name || ref.UID != service.UID {
			return false, nil
		}
		hasBackend := false
		for _, ep := range slice.Endpoints {
			// An explicitly unready endpoint cannot receive traffic unless it
			// is serving and terminating (kube-proxy's local fallback).
			fallback := ptr.Deref(ep.Conditions.Terminating, false) && ptr.Deref(ep.Conditions.Serving, true)
			if !ptr.Deref(ep.Conditions.Ready, true) && !fallback {
				continue
			}
			if !routeEndpointReady(ep, pods, family) {
				return false, nil
			}
			hasBackend = true
		}
		if hasBackend {
			if !slicePortsMatch(slice.Ports, wantedPorts) {
				return false, nil
			}
			seen[family] = true
		}
	}
	return len(seen) == len(service.Spec.IPFamilies), nil
}

func serviceRoutePortsMatch(actual, wanted []corev1.ServicePort) bool {
	if len(wanted) == 0 || len(actual) != len(wanted) {
		return false
	}
	for _, port := range wanted {
		if !slices.ContainsFunc(actual, func(p corev1.ServicePort) bool {
			return p.Name == port.Name && p.Protocol == port.Protocol && p.Port == port.Port && p.TargetPort == port.TargetPort && (port.NodePort == 0 || p.NodePort == port.NodePort)
		}) {
			return false
		}
	}
	return true
}

func slicePortsMatch(actual []discoveryv1.EndpointPort, wanted []corev1.ServicePort) bool {
	if len(actual) != len(wanted) {
		return false
	}
	for _, port := range wanted {
		if !slices.ContainsFunc(actual, func(p discoveryv1.EndpointPort) bool {
			return p.Name != nil && *p.Name == port.Name && p.Protocol != nil && *p.Protocol == port.Protocol && p.Port != nil && *p.Port == port.TargetPort.IntVal
		}) {
			return false
		}
	}
	return true
}

func routeEndpointReady(ep discoveryv1.Endpoint, pods map[types.UID]*corev1.Pod, family corev1.IPFamily) bool {
	if !ptr.Deref(ep.Conditions.Ready, false) || !ptr.Deref(ep.Conditions.Serving, true) || ptr.Deref(ep.Conditions.Terminating, false) ||
		ep.TargetRef == nil || ep.TargetRef.Kind != "Pod" || len(ep.Addresses) == 0 {
		return false
	}
	pod := pods[ep.TargetRef.UID]
	if pod == nil || ep.TargetRef.Namespace != pod.Namespace || ep.TargetRef.Name != pod.Name || (ep.NodeName != nil && *ep.NodeName != pod.Spec.NodeName) {
		return false
	}
	for _, address := range ep.Addresses {
		ip, err := netip.ParseAddr(address)
		if err != nil || (ip.Is4() && family != corev1.IPv4Protocol) || (ip.Is6() && family != corev1.IPv6Protocol) {
			return false
		}
		if !slices.ContainsFunc(pod.Status.PodIPs, func(p corev1.PodIP) bool {
			podIP, err := netip.ParseAddr(p.IP)
			return err == nil && podIP == ip
		}) {
			return false
		}
	}
	return true
}

// The selector alone cannot establish ownership. A sentinel Pod is controlled
// by a ReplicaSet, while a game Pod is a direct child of the StatefulSet.
func (r *GameServerReconciler) serviceRoutePods(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate, target string) (map[types.UID]*corev1.Pod, string, error) {
	reader := r.hostportReader()
	key := client.ObjectKeyFromObject(gs)
	var workload client.Object = &appsv1.StatefulSet{}
	if target == sentinelValue {
		workload = &appsv1.Deployment{}
		key.Name += "-waker"
	}
	if err := reader.Get(ctx, key, workload); err != nil {
		return nil, "", client.IgnoreNotFound(err)
	}
	if workload.GetUID() == "" || !hasSoleController(workload, gs, "GameServer") || !workload.GetDeletionTimestamp().IsZero() {
		return nil, "The workload is being deleted or its owner has changed.", nil
	}
	var list corev1.PodList
	if err := reader.List(ctx, &list, client.InNamespace(gs.Namespace), client.MatchingLabels(serviceRouteSelector(gs, target))); err != nil {
		return nil, "", err
	}
	var detail string
	if dep, ok := workload.(*appsv1.Deployment); ok {
		for _, cond := range dep.Status.Conditions {
			if cond.Type == appsv1.DeploymentReplicaFailure && cond.Status == corev1.ConditionTrue {
				detail = cond.Reason + ": " + cond.Message
			}
		}
	}
	pods := make(map[types.UID]*corev1.Pod, len(list.Items))
	for i := range list.Items {
		pod := &list.Items[i]
		if pod.UID == "" || !pod.DeletionTimestamp.IsZero() || pod.Spec.NodeName == "" || pod.Status.Phase != corev1.PodRunning || !podReady(pod) {
			if detail == "" {
				detail = serviceRoutePodWait(pod)
			}
			continue // Unready Pods cannot satisfy any published endpoint below.
		}
		if target == sentinelValue {
			owned, err := sentinelPodControlledBy(ctx, reader, pod, workload)
			if err != nil {
				return nil, "", err
			}
			if !owned || !sentinelPodHasListenerProbe(pod, tmpl) {
				return nil, "A selected Pod lacks the expected sentinel owner or listener readiness probe.", nil
			}
		} else if !soleWorkloadController(pod, workload, "StatefulSet") || !gamePodHasRoutePorts(pod, svcPortsFromTemplate(tmpl, gs)) {
			return nil, "The selected game Pod lacks the expected owner or advertised ports.", nil
		}
		pods[pod.UID] = pod
	}
	if len(pods) > 0 {
		detail = ""
	}
	return pods, detail, nil
}

func sentinelPodControlledBy(ctx context.Context, reader client.Reader, pod *corev1.Pod, dep client.Object) (bool, error) {
	owner := metav1.GetControllerOf(pod)
	if owner == nil || len(pod.OwnerReferences) != 1 || owner.Kind != "ReplicaSet" || owner.APIVersion != "apps/v1" || owner.Name == "" {
		return false, nil
	}
	var rs appsv1.ReplicaSet
	if err := reader.Get(ctx, client.ObjectKey{Namespace: pod.Namespace, Name: owner.Name}, &rs); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return rs.DeletionTimestamp == nil && soleWorkloadController(pod, &rs, "ReplicaSet") && soleWorkloadController(&rs, dep, "Deployment"), nil
}

// Selectors can match an earlier server's Pods. Only a live workload
// controlled by this GameServer may supply endpoint addresses or health.
// A draining game Pod can still establish the last Hostport node.
func serverListenerPods(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer, target string, pods []corev1.Pod) ([]corev1.Pod, error) {
	if len(pods) == 0 {
		return nil, nil
	}
	key := client.ObjectKeyFromObject(gs)
	var workload client.Object
	switch target {
	case "gameplane-game":
		workload = &appsv1.StatefulSet{}
	case sentinelValue:
		workload = &appsv1.Deployment{}
		key.Name += "-waker"
	default:
		return nil, nil
	}
	if err := reader.Get(ctx, key, workload); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if workload.GetUID() == "" || workload.GetDeletionTimestamp() != nil || !hasSoleController(workload, gs, "GameServer") {
		return nil, nil
	}
	var current []corev1.Pod
	for i := range pods {
		pod := &pods[i]
		if pod.UID == "" {
			continue
		}
		if target == sentinelValue {
			owned, err := sentinelPodControlledBy(ctx, reader, pod, workload)
			if err != nil {
				return nil, err
			}
			if !owned {
				continue
			}
		} else if pod.Name != gs.Name+"-0" || !soleWorkloadController(pod, workload, "StatefulSet") {
			continue
		}
		current = append(current, *pod)
	}
	return current, nil
}

func serviceRoutePodWait(pod *corev1.Pod) string {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
			return fmt.Sprintf("Pod %s: %s. %s", pod.Name, cond.Reason, cond.Message)
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if wait := status.State.Waiting; wait != nil {
			return fmt.Sprintf("Container %s: %s. %s", status.Name, wait.Reason, wait.Message)
		}
	}
	return ""
}

func sentinelPodHasListenerProbe(pod *corev1.Pod, tmpl *gameplanev1alpha1.GameTemplate) bool {
	for _, c := range pod.Spec.Containers {
		if c.Name == "sentinel" && c.ReadinessProbe != nil && c.ReadinessProbe.Exec != nil && slices.Equal(c.ReadinessProbe.Exec.Command, []string{sentinelReadinessCommand}) {
			return slices.ContainsFunc(c.Env, func(v corev1.EnvVar) bool {
				return v.Name == "PORTS_CONFIG" && v.Value == buildSentinelPortConfig(tmpl)
			})
		}
	}
	return false
}

func gamePodHasRoutePorts(pod *corev1.Pod, wanted []corev1.ServicePort) bool {
	for _, c := range pod.Spec.Containers {
		if c.Name != gameContainerName {
			continue
		}
		for _, port := range wanted {
			if !slices.ContainsFunc(c.Ports, func(p corev1.ContainerPort) bool {
				return p.Name == port.Name && p.ContainerPort == port.TargetPort.IntVal && p.Protocol == port.Protocol
			}) {
				return false
			}
		}
		return len(wanted) > 0
	}
	return false
}
