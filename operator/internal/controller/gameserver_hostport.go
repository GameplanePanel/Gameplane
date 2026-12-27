package controller

import (
	"context"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	// Unlike nodeAnnotation (the current Pod's dashboard location), these
	// survive sleep, Pod deletion and operator restarts. Reusing a node name
	// after replacement must not silently redirect the advertised endpoint.
	hostportNodeAnnotation    = "gameplane.local/hostport-node"
	hostportNodeUIDAnnotation = "gameplane.local/hostport-node-uid"
	hostportWakeCondition     = "HostportWakeReady"
)

// +kubebuilder:rbac:groups=core,resources=nodes,verbs=get

func (r *GameServerReconciler) hostportReader() client.Reader {
	if r.APIReader != nil {
		return r.APIReader
	}
	return r.Client
}

// hostportEndpointNode returns the recorded node only while its identity is
// intact. Readiness is separate: a temporarily NotReady node may still host a
// running game, but a missing, deleting or replacement node cannot authorize it.
func (r *GameServerReconciler) hostportEndpointNode(ctx context.Context, gs *gameplanev1alpha1.GameServer) (*corev1.Node, error) {
	var node corev1.Node
	if err := r.hostportReader().Get(ctx, client.ObjectKey{Name: gs.Annotations[hostportNodeAnnotation]}, &node); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read Hostport endpoint node: %w", err)
	}
	if !node.DeletionTimestamp.IsZero() || gs.Annotations[hostportNodeUIDAnnotation] == "" || string(node.UID) != gs.Annotations[hostportNodeUIDAnnotation] {
		return nil, nil
	}
	return &node, nil
}

// An architecture change cannot silently move the address players use.
// Missing, replaced and deleting nodes still follow the Hostport identity-loss fence.
func (r *GameServerReconciler) validateHostportArchitecture(ctx context.Context, gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) error {
	required := tmpl.Spec.RequiredNodeArchitecture
	if required == "" || gs.Spec.Networking.Expose != "Hostport" || gs.Annotations[hostportNodeAnnotation] == "" {
		return nil
	}
	node, err := r.hostportEndpointNode(ctx, gs)
	if err != nil || node == nil {
		return err
	}
	if arch := node.Labels[corev1.LabelArchStable]; arch != required {
		return workloadPolicyRejection{fmt.Errorf(
			"recorded Hostport endpoint node %q has %s=%q but the template requires %q. Explicitly migrate the endpoint to a compatible worker",
			node.Name, corev1.LabelArchStable, arch, required)}
	}
	return nil
}

// hostportReservedPorts are node ports a Hostport game must never bind.
// hostPort is implemented by a DNAT rule for the node's own addresses, so a
// game pod with one of these as its host port takes the traffic meant for the
// node's control plane, kubelet, etcd or CNI overlay (players can still reach
// such a game through NodePort or LoadBalancer, which use their own ports).
var hostportReservedPorts = map[int32]string{
	2379:  "etcd",
	2380:  "etcd peer",
	6443:  "Kubernetes API server",
	8472:  "flannel VXLAN",
	10250: "kubelet",
	10255: "kubelet read-only",
	10256: "kube-proxy health",
	10257: "kube-controller-manager",
	10259: "kube-scheduler",
	51820: "flannel WireGuard",
	51821: "flannel WireGuard IPv6",
}

// validateHostportPorts refuses Hostport exposure when an advertised game
// port would bind a privileged (below 1024) or reserved node port. The check
// covers the game pod and the sentinel, which bind the same advertised ports.
// It returns a workloadPolicyRejection, so a suspended server can still drain
// (reconcileRejectedGameWorkload) and a rollout is refused before it starts.
func validateHostportPorts(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) error {
	if gs.Spec.Networking.Expose != "Hostport" {
		return nil
	}
	for _, p := range tmpl.Spec.Ports {
		if !p.Advertise {
			continue
		}
		if p.ContainerPort < 1024 {
			return workloadPolicyRejection{fmt.Errorf("networking.expose=Hostport cannot bind port %d (%s): host ports below 1024 are reserved for the node; use NodePort or LoadBalancer", p.ContainerPort, p.Name)}
		}
		if use, ok := hostportReservedPorts[p.ContainerPort]; ok {
			return workloadPolicyRejection{fmt.Errorf("networking.expose=Hostport cannot bind port %d (%s): the node uses it for the %s; use NodePort or LoadBalancer", p.ContainerPort, p.Name, use)}
		}
	}
	return nil
}

func hostportNodeReady(node *corev1.Node) bool {
	for _, condition := range node.Status.Conditions {
		if condition.Type == corev1.NodeReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// sentinelBackstopPending polls Hostport only until the listener is ready.
// Service-backed sentinel handoffs retain their existing watch backstop.
func sentinelBackstopPending(plan sentinelPlan) bool {
	if plan.hostportCondition != nil {
		return plan.hostportCondition.Status != metav1.ConditionTrue
	}
	return plan.wantSentinel
}

func hostportCondition(gs *gameplanev1alpha1.GameServer, reason, message string, ready bool) *metav1.Condition {
	status := metav1.ConditionFalse
	if ready {
		status = metav1.ConditionTrue
	}
	return &metav1.Condition{Type: hostportWakeCondition, Status: status, Reason: reason, Message: message, ObservedGeneration: gs.Generation}
}

// planHostportSentinel never transfers a port based on replica status or a
// cached Pod absence. Producers must first stop, then their actual Pods must
// disappear. All waits return a plan so the remaining reconciliation proceeds.
func (r *GameServerReconciler) planHostportSentinel(ctx context.Context, gs *gameplanev1alpha1.GameServer, idle idleState) (sentinelPlan, error) {
	reader := r.hostportReader()
	var gamePods, sentinelPods corev1.PodList
	for _, entry := range []struct {
		name string
		pods *corev1.PodList
	}{{"gameplane-game", &gamePods}, {sentinelValue, &sentinelPods}} {
		if err := reader.List(ctx, entry.pods, client.InNamespace(gs.Namespace), client.MatchingLabels{"app.kubernetes.io/name": entry.name, "app.kubernetes.io/instance": gs.Name}); err != nil {
			return sentinelPlan{}, err
		}
	}
	ownedGames, err := serverListenerPods(ctx, reader, gs, "gameplane-game", gamePods.Items)
	if err != nil {
		return sentinelPlan{}, err
	}
	var ownedSentinels []corev1.Pod
	if idle == idleAsleep {
		ownedSentinels, err = serverListenerPods(ctx, reader, gs, sentinelValue, sentinelPods.Items)
		if err != nil {
			return sentinelPlan{}, err
		}
	}
	plan := sentinelPlan{}
	hostportPending := func(reason, message string) {
		plan.hostportCondition = hostportCondition(gs, reason, message, false)
	}
	nodeName := gs.Annotations[hostportNodeAnnotation]
	// Record the endpoint before the first sleep scales down the game. Doing
	// this during sleep also avoids rolling an already-running game merely to
	// add the new affinity after an operator upgrade.
	if nodeName == "" && idle == idleAsleep {
		for _, pod := range ownedGames {
			if pod.Name == gs.Name+"-0" && pod.Spec.NodeName != "" {
				nodeName = pod.Spec.NodeName
				break
			}
		}
		if nodeName != "" {
			var node corev1.Node
			if err := reader.Get(ctx, client.ObjectKey{Name: nodeName}, &node); err != nil {
				if !apierrors.IsNotFound(err) {
					return sentinelPlan{}, err
				}
			}
			base := gs.DeepCopy()
			if gs.Annotations == nil {
				gs.Annotations = map[string]string{}
			}
			gs.Annotations[hostportNodeAnnotation] = nodeName
			gs.Annotations[hostportNodeUIDAnnotation] = string(node.UID)
			if err := r.Patch(ctx, gs, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
				return sentinelPlan{}, err
			}
		}
	}
	if nodeName == "" && idle == idleAsleep {
		hostportPending("EndpointNodeUnknown", "No game endpoint node has been recorded; start the game before enabling sleep.")
		return plan, nil
	}
	if nodeName != "" {
		node, err := r.hostportEndpointNode(ctx, gs)
		if err != nil {
			return plan, err
		}
		if node == nil {
			plan.blockGame = true
			hostportPending("EndpointNodeUnavailable", fmt.Sprintf("Hostport endpoint node %q is missing, replaced or deleting; restore that node or explicitly migrate the endpoint.", nodeName))
			return plan, nil
		}
		if !hostportNodeReady(node) {
			plan.blockGame = true
			if idle == idleAsleep {
				for _, pod := range ownedSentinels {
					if pod.Spec.NodeName == nodeName && pod.DeletionTimestamp.IsZero() && pod.Status.Phase == corev1.PodRunning {
						plan.wantSentinel = true
						break
					}
				}
			}
			for _, pod := range ownedGames {
				if pod.Name == gs.Name+"-0" && pod.Spec.NodeName == nodeName && pod.DeletionTimestamp.IsZero() && pod.Status.Phase == corev1.PodRunning {
					plan.blockGame = false
					break
				}
			}
			hostportPending("EndpointNodeUnavailable", fmt.Sprintf("Hostport endpoint node %q is not Ready; restore its readiness before starting a listener.", nodeName))
			return plan, nil
		}
	}
	if idle == idleAsleep {
		var ss appsv1.StatefulSet
		err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &ss)
		if err != nil && !apierrors.IsNotFound(err) {
			return plan, err
		}
		if len(gamePods.Items) != 0 || (err == nil && (!currentServerWorkload(&ss, gs) || ss.Spec.Replicas == nil || *ss.Spec.Replicas != 0 || ss.Status.ObservedGeneration < ss.Generation || ss.Status.Replicas != 0)) {
			hostportPending("GameDraining", "Waiting for the game Pod to disappear before acquiring its Hostport.")
			return plan, nil
		}
		plan.wantSentinel = true
		plan.hostportCondition = hostportListenerCondition(gs, ownedSentinels, nodeName)
		plan.routeToSentinel = plan.hostportCondition.Status == metav1.ConditionTrue
		return plan, nil
	}
	var dep appsv1.Deployment
	err = reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-waker"}, &dep)
	if err != nil && !apierrors.IsNotFound(err) {
		return plan, err
	}
	if err == nil || len(sentinelPods.Items) != 0 {
		plan.blockGame = true
		hostportPending("SentinelDraining", "Waiting for the sentinel Deployment and Pods to disappear before scheduling the game on its endpoint node.")
		return plan, nil
	}
	plan.hostportCondition = hostportListenerCondition(gs, ownedGames, nodeName)
	return plan, nil
}

func hostportListenerCondition(gs *gameplanev1alpha1.GameServer, pods []corev1.Pod, nodeName string) *metav1.Condition {
	for _, pod := range pods {
		if !pod.DeletionTimestamp.IsZero() {
			continue
		}
		for _, condition := range pod.Status.Conditions {
			if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse && condition.Reason == corev1.PodReasonUnschedulable {
				message := "Hostport listener cannot schedule"
				if nodeName != "" {
					message += fmt.Sprintf(" on endpoint node %q", nodeName)
				}
				return hostportCondition(gs, "EndpointUnschedulable", message+": "+condition.Message, false)
			}
			if condition.Type == corev1.PodReady && condition.Status == corev1.ConditionTrue && (nodeName == "" || pod.Spec.NodeName == nodeName) {
				return hostportCondition(gs, "ListenerReady", "The listener is Ready on the Hostport endpoint node.", true)
			}
		}
	}
	message := "Waiting for a Ready Hostport listener."
	if nodeName != "" {
		message = fmt.Sprintf("Waiting for a Ready listener on endpoint node %q.", nodeName)
	}
	return hostportCondition(gs, "ListenerPending", message, false)
}

// hostportAffinity ANDs node identity into every OR alternative, retaining
// user selectors, pod affinity and anti-affinity. Empty selectors still match
// no nodes; setting PodSpec.NodeName would bypass the scheduler's port checks.
func hostportAffinity(gs *gameplanev1alpha1.GameServer) *corev1.Affinity {
	affinity := gs.Spec.Affinity.DeepCopy()
	node := gs.Annotations[hostportNodeAnnotation]
	if gs.Spec.Networking.Expose != "Hostport" || node == "" {
		return affinity
	}
	if affinity == nil {
		affinity = &corev1.Affinity{}
	}
	if affinity.NodeAffinity == nil {
		affinity.NodeAffinity = &corev1.NodeAffinity{}
	}
	if affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution = &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{}}}
		// This newly created term intentionally matches the endpoint node.
		affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchFields = []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{node}}}
		return affinity
	}
	for i := range affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms {
		term := &affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[i]
		if len(term.MatchExpressions) == 0 && len(term.MatchFields) == 0 {
			continue
		}
		term.MatchFields = append(term.MatchFields, corev1.NodeSelectorRequirement{Key: "metadata.name", Operator: corev1.NodeSelectorOpIn, Values: []string{node}})
	}
	return affinity
}
