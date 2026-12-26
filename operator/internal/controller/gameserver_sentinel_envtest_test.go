//go:build envtest

package controller

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// ---------------------------------------------------------------------
// Sub-function tests: reconcileSentinel / reconcileGameDirectServiceFromTemplate
// called directly against a hand-built reconciler on the plain envtest
// client. Deliberately NOT started under startMgr/withGameServerReconciler:
// none of these need a live background controller loop, and starting one
// anyway raced it against the manually-driven calls below (flagged in
// review — a latent, non-deterministic source of test flakiness).
//
// Each GameTemplate uses a uniqueName(...): GameTemplate is cluster-scoped
// (see operator/internal/controller's CRD-scope conventions), envtest boots
// one shared apiserver for the whole test binary (suite_envtest_test.go's
// TestMain), and a fixed name reused by more than one subtest below would
// collide on create.
// ---------------------------------------------------------------------

func wakeableTestTemplate(name, wakeProtocol string) *gameplanev1alpha1.GameTemplate {
	return &gameplanev1alpha1.GameTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: gameplanev1alpha1.GameTemplateSpec{
			DisplayName: "Test " + name,
			Game:        name,
			Version:     "test",
			Image:       "ghcr.io/test/" + name + ":latest",
			Ports: []gameplanev1alpha1.GamePort{{
				Name:          "game",
				ContainerPort: 25565,
				Protocol:      corev1.ProtocolTCP,
				Advertise:     true,
				WakeProtocol:  wakeProtocol,
			}},
		},
	}
}

func armedIdleSpec() *gameplanev1alpha1.IdleSpec {
	return &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true}
}

func TestSentinelReconciliation(t *testing.T) {
	t.Run("sentinel created when wanted", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		tmpl := wakeableTestTemplate(uniqueName("sentinel-tmpl"), "minecraft")
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-sentinel-create", Namespace: ns},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
				Idle:        armedIdleSpec(),
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme}
		if err := r.reconcileSentinel(ctx, gs, tmpl, true); err != nil {
			t.Fatalf("reconcileSentinel: %v", err)
		}

		var dep appsv1.Deployment
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-sentinel-create-waker", Namespace: ns,
		}, &dep); err != nil {
			t.Fatalf("get sentinel deployment: %v", err)
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 {
			t.Errorf("want 1 replica, got %v", dep.Spec.Replicas)
		}
		if dep.Spec.Selector.MatchLabels["app.kubernetes.io/name"] != "gameplane-waker" {
			t.Error("sentinel label not set correctly")
		}
	})

	t.Run("sentinel deleted when not wanted", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		tmpl := wakeableTestTemplate(uniqueName("sentinel-tmpl"), "minecraft")
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-sentinel-delete", Namespace: ns},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
				Idle:        armedIdleSpec(),
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme}
		// Create it first so there is something to delete.
		if err := r.reconcileSentinel(ctx, gs, tmpl, true); err != nil {
			t.Fatalf("reconcileSentinel create: %v", err)
		}
		if err := r.reconcileSentinel(ctx, gs, tmpl, false); err != nil {
			t.Fatalf("reconcileSentinel delete: %v", err)
		}

		var dep appsv1.Deployment
		err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-sentinel-delete-waker", Namespace: ns,
		}, &dep)
		if err == nil {
			t.Error("sentinel should be deleted when not wanted")
		}
	})

	t.Run("sentinel Deployment uses the correct ServiceAccount", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		tmpl := wakeableTestTemplate(uniqueName("sentinel-tmpl"), "minecraft")
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-sentinel-sa", Namespace: ns},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
				Idle:        armedIdleSpec(),
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme}
		if err := r.reconcileSentinel(ctx, gs, tmpl, true); err != nil {
			t.Fatalf("reconcileSentinel: %v", err)
		}

		var dep appsv1.Deployment
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-sentinel-sa-waker", Namespace: ns,
		}, &dep); err != nil {
			t.Fatalf("get sentinel deployment: %v", err)
		}
		if dep.Spec.Template.Spec.ServiceAccountName != "test-sentinel-sa-waker-sa" {
			t.Errorf("ServiceAccountName = %q, want %q", dep.Spec.Template.Spec.ServiceAccountName, "test-sentinel-sa-waker-sa")
		}
	})

	t.Run("Hostport mode sets HostPort on sentinel container", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		tmpl := wakeableTestTemplate(uniqueName("sentinel-tmpl"), "minecraft")
		tmpl.Spec.RequiredNodeArchitecture = "amd64"
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		policy, _, _ := gamePolicyFixture(t)
		node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: uniqueName("sentinel-node"), Labels: map[string]string{policy.PoolLabel: policy.PoolValue, corev1.LabelArchStable: "amd64"}}}
		if err := k8sClient.Create(ctx, node); err != nil {
			t.Fatalf("create node: %v", err)
		}
		deleteCleanup(t, node)
		node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
		if err := k8sClient.Status().Update(ctx, node); err != nil {
			t.Fatalf("mark node Ready: %v", err)
		}

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-sentinel-hostport", Namespace: ns, Annotations: map[string]string{
				hostportNodeAnnotation: node.Name, hostportNodeUIDAnnotation: string(node.UID),
			}},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
				Idle:        armedIdleSpec(),
				Networking:  gameplanev1alpha1.GameServerNetworking{Expose: "Hostport"},
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme,
			GameWorkloadPolicy: policy, AuxiliaryWorkerPool: &AuxiliaryWorkerPool{key: policy.PoolLabel, value: "relays"}}
		if err := r.reconcileSentinel(ctx, gs, tmpl, true); err != nil {
			t.Fatalf("reconcileSentinel: %v", err)
		}

		var dep appsv1.Deployment
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-sentinel-hostport-waker", Namespace: ns,
		}, &dep); err != nil {
			t.Fatalf("get sentinel deployment: %v", err)
		}
		pod := dep.Spec.Template.Spec
		if pod.NodeSelector[corev1.LabelArchStable] != "amd64" || pod.NodeSelector[policy.PoolLabel] != policy.PoolValue || len(pod.Tolerations) != 1 || pod.Tolerations[0].Value != policy.PoolValue ||
			pod.Affinity == nil || pod.Affinity.NodeAffinity == nil {
			t.Fatalf("hostport listener lost game pool or endpoint affinity: %+v", pod)
		}
		if len(dep.Spec.Template.Spec.Containers) == 0 {
			t.Fatal("no containers in sentinel deployment")
		}
		if dep.Spec.Replicas == nil || *dep.Spec.Replicas != 1 {
			t.Fatal("valid endpoint did not start the sentinel")
		}
		container := dep.Spec.Template.Spec.Containers[0]
		if len(container.Ports) == 0 {
			t.Fatal("no ports in sentinel container")
		}
		if port := container.Ports[0]; port.HostPort != 25565 {
			t.Errorf("HostPort should be 25565, got %d", port.HostPort)
		}
	})

	t.Run("game-direct Service created and synced when eligible", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		tmpl := wakeableTestTemplate(uniqueName("sentinel-tmpl"), "minecraft")
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-game-direct", Namespace: ns},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
				Idle:        armedIdleSpec(),
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme}
		if err := r.reconcileGameDirectServiceFromTemplate(ctx, gs, tmpl); err != nil {
			t.Fatalf("reconcileGameDirectServiceFromTemplate: %v", err)
		}

		var svc corev1.Service
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-game-direct-game-direct", Namespace: ns,
		}, &svc); err != nil {
			t.Fatalf("get game-direct service: %v", err)
		}
		if svc.Spec.Selector["app.kubernetes.io/name"] != "gameplane-game" {
			t.Error("game-direct Service selector should point to game pod")
		}
		if !svc.Spec.PublishNotReadyAddresses {
			t.Error("PublishNotReadyAddresses should be true")
		}
	})

	t.Run("game-direct Service absent when wake-on-connect not armed", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		// No WakeProtocol on the port and no Idle spec on the GameServer:
		// wakeOnConnectEligible must be false, so this Service should never
		// be created for the majority of GameServers that don't use this
		// feature.
		name := uniqueName("sentinel-tmpl")
		tmpl := &gameplanev1alpha1.GameTemplate{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: gameplanev1alpha1.GameTemplateSpec{
				DisplayName: "Test " + name,
				Game:        name,
				Version:     "test",
				Image:       "ghcr.io/test/" + name + ":latest",
				Ports: []gameplanev1alpha1.GamePort{{
					Name: "game", ContainerPort: 25565, Protocol: corev1.ProtocolTCP, Advertise: true,
				}},
			},
		}
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-game-direct-ineligible", Namespace: ns},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme}
		if err := r.reconcileGameDirectServiceFromTemplate(ctx, gs, tmpl); err != nil {
			t.Fatalf("reconcileGameDirectServiceFromTemplate: %v", err)
		}

		var svc corev1.Service
		err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-game-direct-ineligible-game-direct", Namespace: ns,
		}, &svc)
		if err == nil {
			t.Error("game-direct Service should not exist when wake-on-connect is not armed")
		}
	})

	// Regression guard for the ClusterIP/NodePort bug: the game-direct
	// Service is unconditionally ClusterIP, but svcPortsFromTemplate
	// legitimately carries spec.networking.portOverrides[].nodePort through
	// for the *main* Service. Before the fix, any GameServer merely using a
	// nodePort override made this CreateOrUpdate fail on every reconcile —
	// the apiserver rejects a nonzero nodePort on a ClusterIP Service — which
	// blocked every step that ran after it, for a GameServer that may not
	// even use wake-on-connect. Runs against the real envtest apiserver, so
	// this actually exercises that admission check rather than mocking it.
	t.Run("game-direct Service strips NodePort from portOverrides", func(t *testing.T) {
		ctx := context.Background()
		ns := newNamespace(t)

		tmpl := wakeableTestTemplate(uniqueName("sentinel-tmpl"), "minecraft")
		if err := k8sClient.Create(ctx, tmpl); err != nil {
			t.Fatalf("create template: %v", err)
		}
		deleteCleanup(t, tmpl)

		gs := &gameplanev1alpha1.GameServer{
			ObjectMeta: metav1.ObjectMeta{Name: "test-game-direct-nodeport", Namespace: ns},
			Spec: gameplanev1alpha1.GameServerSpec{
				TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
				Idle:        armedIdleSpec(),
				Networking: gameplanev1alpha1.GameServerNetworking{
					Expose:        "NodePort",
					PortOverrides: []gameplanev1alpha1.PortOverride{{Name: "game", NodePort: 30080}},
				},
			},
		}
		if err := k8sClient.Create(ctx, gs); err != nil {
			t.Fatalf("create gameserver: %v", err)
		}

		r := &GameServerReconciler{Client: k8sClient, APIReader: k8sClient, Scheme: scheme}
		if err := r.reconcileGameDirectServiceFromTemplate(ctx, gs, tmpl); err != nil {
			t.Fatalf("reconcileGameDirectServiceFromTemplate: %v", err)
		}

		var svc corev1.Service
		if err := k8sClient.Get(ctx, types.NamespacedName{
			Name: "test-game-direct-nodeport-game-direct", Namespace: ns,
		}, &svc); err != nil {
			t.Fatalf("get game-direct service: %v", err)
		}
		if svc.Spec.Type != corev1.ServiceTypeClusterIP {
			t.Errorf("game-direct Service type = %v, want ClusterIP", svc.Spec.Type)
		}
		if len(svc.Spec.Ports) != 1 {
			t.Fatalf("want 1 port, got %d", len(svc.Spec.Ports))
		}
		if svc.Spec.Ports[0].NodePort != 0 {
			t.Errorf("NodePort = %d, want 0 (stripped) on a ClusterIP Service", svc.Spec.Ports[0].NodePort)
		}

		// Reconciling again must stay idempotent (CreateOrUpdate's steady
		// state), not flip-flop or error on the second pass.
		if err := r.reconcileGameDirectServiceFromTemplate(ctx, gs, tmpl); err != nil {
			t.Fatalf("reconcileGameDirectServiceFromTemplate (2nd pass): %v", err)
		}
	})
}

// ---------------------------------------------------------------------
// Full-Reconcile tests: these drive the real GameServerReconciler.Reconcile
// via a live controller-runtime manager (startMgr), the same way every
// other envtest file in this package does. This is what fatal bug #1 (the
// Service selector flip undone one line later) needed to be caught: calling
// reconcileSentinel/reconcileService in isolation, as every subtest above
// and every subtest in the original version of this file did, can never
// observe two CreateOrUpdate calls racing on the same object within one
// real Reconcile pass.
// ---------------------------------------------------------------------

func deploymentExists(t *testing.T, ns, name string) bool {
	t.Helper()
	var dep appsv1.Deployment
	err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &dep)
	return err == nil
}

func gameServiceSelectorName(t *testing.T, ns, name string) string {
	t.Helper()
	var svc corev1.Service
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &svc); err != nil {
		return ""
	}
	return svc.Spec.Selector["app.kubernetes.io/name"]
}

func setAsleep(t *testing.T, ns, name string) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		gs := getGameServer(t, ns, name)
		if gs.Annotations == nil {
			gs.Annotations = map[string]string{}
		}
		gs.Annotations[IdleAsleepSinceAnnotation] = time.Now().Format(time.RFC3339)
		return k8sClient.Update(context.Background(), gs)
	}); err != nil {
		t.Fatalf("stamp asleep: %v", err)
	}
}

func clearAsleep(t *testing.T, ns, name string) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		gs := getGameServer(t, ns, name)
		delete(gs.Annotations, IdleAsleepSinceAnnotation)
		return k8sClient.Update(context.Background(), gs)
	}); err != nil {
		t.Fatalf("clear asleep: %v", err)
	}
}

// Envtest has no workload controllers or kubelet. Use the reconciled Pod
// template so the sentinel has the same listener probe it would in a cluster.
func createServiceHandoffPod(t *testing.T, ns, name string, owner metav1.OwnerReference, template corev1.PodTemplateSpec) *corev1.Pod {
	t.Helper()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: template.Labels, OwnerReferences: []metav1.OwnerReference{owner}},
		Spec:       *template.Spec.DeepCopy(),
	}
	pod.Spec.NodeName = "test-worker"
	if err := k8sClient.Create(t.Context(), pod); err != nil {
		t.Fatalf("create Pod %s: %v", name, err)
	}
	return pod
}

func markServiceHandoffPodReady(t *testing.T, pod *corev1.Pod, ip string) {
	t.Helper()
	pod.Status.Phase = corev1.PodRunning
	pod.Status.PodIP = ip
	pod.Status.PodIPs = []corev1.PodIP{{IP: ip}}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if err := k8sClient.Status().Update(t.Context(), pod); err != nil {
		t.Fatalf("mark Pod %s Ready: %v", pod.Name, err)
	}
}

// Hold the old advertised endpoint across both selector changes. The old
// backend must stay running until the EndpointSlice reflects the new target.
func TestGameServer_WakeOnConnectServiceSelector(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconciler(t, ns))
	ctx := context.Background()

	tmpl := wakeableTestTemplate(uniqueName("wakesel-tmpl"), "minecraft")
	if err := k8sClient.Create(ctx, tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)

	gs := &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "wakesel", Namespace: ns},
		Spec: gameplanev1alpha1.GameServerSpec{
			TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
			Idle:        armedIdleSpec(),
		},
	}
	if err := k8sClient.Create(ctx, gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	eventually(t, func() (bool, string) {
		return ssReplicas(t, ns, gs.Name) == 1 && gameServiceSelectorName(t, ns, gs.Name) == "gameplane-game", "game Service or StatefulSet not ready"
	})
	var ss appsv1.StatefulSet
	var svc corev1.Service
	for _, obj := range []client.Object{&ss, &svc} {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(gs), obj); err != nil {
			t.Fatal(err)
		}
	}
	gameOwner := *metav1.NewControllerRef(&ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))
	game := createServiceHandoffPod(t, ns, gs.Name+"-0", gameOwner, ss.Spec.Template)
	markServiceHandoffPodReady(t, game, "10.244.0.11")
	setSSStatus(t, ns, gs.Name, 1, 1)
	slice := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{
			Name:            svc.Name + "-public",
			Namespace:       ns,
			Labels:          map[string]string{discoveryv1.LabelServiceName: svc.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(&svc, corev1.SchemeGroupVersion.WithKind("Service"))},
		},
		AddressType: discoveryv1.AddressTypeIPv4,
	}
	for _, p := range svc.Spec.Ports {
		slice.Ports = append(slice.Ports, discoveryv1.EndpointPort{Name: ptrTo(p.Name), Port: ptrTo(p.TargetPort.IntVal), Protocol: ptrTo(p.Protocol)})
	}
	if err := k8sClient.Create(ctx, slice); err != nil {
		t.Fatal(err)
	}
	publish := func(pod *corev1.Pod) {
		t.Helper()
		slice.Endpoints = []discoveryv1.Endpoint{{
			Addresses:  []string{pod.Status.PodIP},
			Conditions: discoveryv1.EndpointConditions{Ready: ptrTo(true)},
			TargetRef:  &corev1.ObjectReference{Kind: "Pod", Namespace: ns, Name: pod.Name, UID: pod.UID},
		}}
		if err := k8sClient.Update(ctx, slice); err != nil {
			t.Fatalf("publish Pod %s: %v", pod.Name, err)
		}
	}
	publish(game)
	setAgentPlayers(t, ns, gs.Name, ptrTo(int32(0)))
	eventually(t, func() (bool, string) {
		idle := getGameServer(t, ns, gs.Name).Status.Idle
		return idle != nil && idle.EmptySince != nil, "idle clock not started"
	})
	backdateEmptySince(t, ns, gs.Name, 2*time.Hour)
	wakerName := gs.Name + "-waker"
	var dep appsv1.Deployment
	eventually(t, func() (bool, string) {
		err := k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: wakerName}, &dep)
		return err == nil, "sentinel Deployment not created"
	})
	rs := &appsv1.ReplicaSet{
		ObjectMeta: metav1.ObjectMeta{
			Name:            wakerName + "-rs",
			Namespace:       ns,
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(&dep, appsv1.SchemeGroupVersion.WithKind("Deployment"))},
		},
		Spec: appsv1.ReplicaSetSpec{Selector: dep.Spec.Selector, Template: dep.Spec.Template},
	}
	if err := k8sClient.Create(ctx, rs); err != nil {
		t.Fatal(err)
	}
	wakerOwner := *metav1.NewControllerRef(rs, appsv1.SchemeGroupVersion.WithKind("ReplicaSet"))
	waker := createServiceHandoffPod(t, ns, rs.Name+"-pod", wakerOwner, rs.Spec.Template)
	waker.Status.Conditions = []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable",
		Message: "No matching node. " + strings.Repeat("Nœud réservé. ", 25),
	}}
	if err := k8sClient.Status().Update(ctx, waker); err != nil {
		t.Fatal(err)
	}
	sleepWaiting := func(reason, selector string) (bool, string) {
		g := getGameServer(t, ns, gs.Name)
		if g.Annotations[idleSentinelPreparingAnnotation] == "" || g.Annotations[IdleAsleepSinceAnnotation] != "" {
			return false, "expected preparation marker with no completed sleep"
		}
		if g.Status.Idle == nil || g.Status.Idle.Asleep || !strings.HasPrefix(g.Status.Idle.Reason, reason) {
			return false, fmt.Sprintf("expected awake game while %s, got idle=%+v", reason, g.Status.Idle)
		}
		return ssReplicas(t, ns, gs.Name) == 1 && gameServiceSelectorName(t, ns, gs.Name) == selector, "expected live game and selector " + selector
	}
	setDeploymentReady(t, ns, wakerName, 1)
	eventually(t, func() (bool, string) {
		return sleepWaiting("waiting for the wake sentinel to bind its listeners: Pod "+waker.Name+": Unschedulable. No matching node.", "gameplane-game")
	})
	consistently(t, time.Second, func() (bool, string) {
		return sleepWaiting("waiting for the wake sentinel to bind its listeners", "gameplane-game")
	})
	setAgentPlayers(t, ns, gs.Name, ptrTo(int32(0)))
	markServiceHandoffPodReady(t, waker, "10.244.0.12")
	eventually(t, func() (bool, string) {
		return sleepWaiting("waiting for the Service to route to the wake sentinel", sentinelValue)
	})
	publish(waker)
	// EndpointSlice updates can be observed on the bounded route recheck.
	eventuallyWith(t, 20*time.Second, func() (bool, string) {
		g := getGameServer(t, ns, gs.Name)
		if g.Annotations[idleSentinelPreparingAnnotation] != "" || g.Annotations[IdleAsleepSinceAnnotation] == "" {
			return false, "verified sentinel route did not commit sleep"
		}
		return ssReplicas(t, ns, gs.Name) == 0, "game still running after verified sentinel route"
	})
	if err := k8sClient.Delete(ctx, game, &client.DeleteOptions{GracePeriodSeconds: ptrTo(int64(0))}); err != nil {
		t.Fatal(err)
	}
	setSSStatus(t, ns, gs.Name, 0, 0)
	clearAsleep(t, ns, gs.Name)
	eventually(t, func() (bool, string) {
		return ssReplicas(t, ns, gs.Name) == 1, "game not scaled back up"
	})
	game = createServiceHandoffPod(t, ns, gs.Name+"-0", gameOwner, ss.Spec.Template)
	consistently(t, time.Second, func() (bool, string) {
		return gameServiceSelectorName(t, ns, gs.Name) == sentinelValue && deploymentExists(t, ns, wakerName), "sentinel lost before game readiness"
	})
	markServiceHandoffPodReady(t, game, "10.244.0.13")
	setSSStatus(t, ns, gs.Name, 1, 1)
	eventually(t, func() (bool, string) {
		return gameServiceSelectorName(t, ns, gs.Name) == "gameplane-game", "Service did not switch back to the ready game"
	})
	consistently(t, time.Second, func() (bool, string) {
		return deploymentExists(t, ns, wakerName), "sentinel deleted while the public endpoint still points to it"
	})
	publish(game)
	eventuallyWith(t, 20*time.Second, func() (bool, string) {
		err := k8sClient.Get(ctx, client.ObjectKeyFromObject(&dep), &dep)
		return apierrors.IsNotFound(err), "sentinel not deleted after game endpoint publication"
	})
}

// TestGameServer_WakeOnConnectHostportNoHoldOpen locks in the deliberate
// Hostport asymmetry documented on planSentinel: the sentinel and the game
// pod bind the same host port, so on wake the sentinel must be torn down
// immediately rather than held open for the game pod to become Ready —
// otherwise the game pod could never even schedule.
func TestGameServer_WakeOnConnectHostportNoHoldOpen(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconciler(t, ns))
	ctx := context.Background()

	tmpl := wakeableTestTemplate(uniqueName("wakehp-tmpl"), "minecraft")
	if err := k8sClient.Create(ctx, tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)

	gs := &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "wakehp", Namespace: ns},
		Spec: gameplanev1alpha1.GameServerSpec{
			TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: tmpl.Name},
			Idle:        armedIdleSpec(),
			Networking:  gameplanev1alpha1.GameServerNetworking{Expose: "Hostport"},
		},
	}
	if err := k8sClient.Create(ctx, gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}

	eventually(t, func() (bool, string) {
		return ssReplicas(t, ns, "wakehp") == 1, "statefulset not scaled up yet"
	})
	setSSStatus(t, ns, "wakehp", 1, 1)
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: uniqueName("hostport-node")}}
	if err := k8sClient.Create(ctx, node); err != nil {
		t.Fatal(err)
	}
	deleteCleanup(t, node)
	node.Status.Conditions = []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}
	if err := k8sClient.Status().Update(ctx, node); err != nil {
		t.Fatal(err)
	}
	gamePod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "wakehp-0", Namespace: ns, Labels: map[string]string{"app.kubernetes.io/name": "gameplane-game", "app.kubernetes.io/instance": gs.Name}}, Spec: corev1.PodSpec{NodeName: node.Name, Containers: []corev1.Container{{Name: "game", Image: "busybox"}}}}
	var gameWorkload appsv1.StatefulSet
	if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(gs), &gameWorkload); err != nil {
		t.Fatal(err)
	}
	gamePod.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(&gameWorkload, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}
	if err := k8sClient.Create(ctx, gamePod); err != nil {
		t.Fatal(err)
	}

	setAsleep(t, ns, "wakehp")
	eventually(t, func() (bool, string) { return ssReplicas(t, ns, gs.Name) == 0, "game not scaled down" })
	consistently(t, time.Second, func() (bool, string) {
		return !deploymentExists(t, ns, "wakehp-waker"), "sentinel overlaps the live game Pod"
	})
	zero := int64(0)
	if err := k8sClient.Delete(ctx, gamePod, &client.DeleteOptions{GracePeriodSeconds: &zero}); err != nil {
		t.Fatal(err)
	}
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var ss appsv1.StatefulSet
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: gs.Name}, &ss); err != nil {
			return err
		}
		ss.Status.Replicas, ss.Status.ReadyReplicas = 0, 0
		ss.Status.ObservedGeneration = ss.Generation
		return k8sClient.Status().Update(ctx, &ss)
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, string) {
		return deploymentExists(t, ns, "wakehp-waker"), "sentinel deployment not created"
	})
	setDeploymentReady(t, ns, "wakehp-waker", 1)
	setSSStatus(t, ns, "wakehp", 0, 0)

	// Wake it, but do NOT mark the game pod Ready — in the three
	// Service-backed modes this would keep the sentinel alive; in Hostport
	// mode it must not, because the game pod cannot even schedule while
	// the sentinel still holds the port.
	clearAsleep(t, ns, "wakehp")

	eventually(t, func() (bool, string) {
		var dep appsv1.Deployment
		err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "wakehp-waker"}, &dep)
		return err == nil && !dep.DeletionTimestamp.IsZero(), "sentinel foreground deletion not requested"
	})
	consistently(t, time.Second, func() (bool, string) {
		return ssReplicas(t, ns, gs.Name) == 0, "game restarted before sentinel producer disappeared"
	})
	// envtest has no garbage collector: finish foreground deletion explicitly.
	var dep appsv1.Deployment
	if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "wakehp-waker"}, &dep); err != nil {
		t.Fatal(err)
	}
	dep.Finalizers = nil
	if err := k8sClient.Update(ctx, &dep); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, string) {
		return ssReplicas(t, ns, gs.Name) == 1, "game did not resume after sentinel deletion"
	})
}
