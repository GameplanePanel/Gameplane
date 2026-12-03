package controller

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

type serviceRouteFixture struct {
	gs      *gameplanev1alpha1.GameServer
	tmpl    *gameplanev1alpha1.GameTemplate
	service *corev1.Service
	dep     *appsv1.Deployment
	rs      *appsv1.ReplicaSet
	pod     *corev1.Pod
	v4, v6  *discoveryv1.EndpointSlice
}

func newServiceRouteFixture() *serviceRouteFixture {
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: "games", UID: types.UID(name + "-uid")}
	}
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: meta("world")}
	tmpl := &gameplanev1alpha1.GameTemplate{}
	tmpl.Spec.Ports = []gameplanev1alpha1.GamePort{
		{Name: "main", ContainerPort: 25565, Advertise: true, Protocol: corev1.ProtocolTCP, WakeProtocol: "minecraft"},
		{Name: "query", ContainerPort: 19132, Advertise: true, Protocol: corev1.ProtocolUDP, WakeProtocol: "generic"},
	}
	gsRef := *metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))
	service := &corev1.Service{ObjectMeta: meta(gs.Name)}
	service.UID = "service-uid"
	service.OwnerReferences = []metav1.OwnerReference{gsRef}
	service.Spec = corev1.ServiceSpec{Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.96.0.5", IPFamilies: []corev1.IPFamily{corev1.IPv4Protocol, corev1.IPv6Protocol},
		Selector: serviceRouteSelector(gs, sentinelValue), Ports: svcPortsFromTemplate(tmpl, gs)}
	dep := &appsv1.Deployment{ObjectMeta: meta(gs.Name + "-waker")}
	dep.OwnerReferences = []metav1.OwnerReference{gsRef}
	rs := &appsv1.ReplicaSet{ObjectMeta: meta("world-waker-rs")}
	rs.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(dep, appsv1.SchemeGroupVersion.WithKind("Deployment"))}
	pod := &corev1.Pod{ObjectMeta: meta("world-waker-pod")}
	pod.Labels = serviceRouteSelector(gs, sentinelValue)
	pod.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(rs, appsv1.SchemeGroupVersion.WithKind("ReplicaSet"))}
	pod.Spec.NodeName = "worker"
	pod.Spec.Containers = []corev1.Container{{Name: "sentinel", Env: []corev1.EnvVar{{Name: "PORTS_CONFIG", Value: buildSentinelPortConfig(tmpl)}},
		ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{sentinelReadinessCommand}}}}}}
	pod.Status = corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		PodIPs: []corev1.PodIP{{IP: "10.0.0.7"}, {IP: "fd00::7"}}}
	slice := func(family discoveryv1.AddressType, address string) *discoveryv1.EndpointSlice {
		s := &discoveryv1.EndpointSlice{ObjectMeta: meta("world-" + strings.ToLower(string(family))), AddressType: family}
		s.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(service, corev1.SchemeGroupVersion.WithKind("Service"))}
		s.Labels = map[string]string{discoveryv1.LabelServiceName: service.Name}
		for _, p := range service.Spec.Ports {
			s.Ports = append(s.Ports, discoveryv1.EndpointPort{Name: ptr.To(p.Name), Port: ptr.To(p.TargetPort.IntVal), Protocol: ptr.To(p.Protocol)})
		}
		s.Endpoints = []discoveryv1.Endpoint{{Addresses: []string{address}, Conditions: discoveryv1.EndpointConditions{Ready: ptr.To(true)},
			TargetRef: &corev1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name, UID: pod.UID}}}
		return s
	}
	return &serviceRouteFixture{gs: gs, tmpl: tmpl, service: service, dep: dep, rs: rs, pod: pod,
		v4: slice(discoveryv1.AddressTypeIPv4, pod.Status.PodIPs[0].IP), v6: slice(discoveryv1.AddressTypeIPv6, pod.Status.PodIPs[1].IP)}
}

func (f *serviceRouteFixture) reconciler(t *testing.T, extra ...client.Object) *GameServerReconciler {
	t.Helper()
	scheme := wipeScheme(t)
	if err := discoveryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	objects := []client.Object{f.gs, f.service, f.dep, f.rs, f.pod, f.v4, f.v6}
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objects, extra...)...).Build()
	return &GameServerReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), APIReader: reader, Scheme: scheme}
}

func TestSentinelServiceRouteRequiresEveryEndpointAndFamily(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*serviceRouteFixture)
	}{
		{"ready", nil},
		{"former service UID", func(f *serviceRouteFixture) { f.v4.OwnerReferences[0].UID = "old-service" }},
		{"former deployment UID", func(f *serviceRouteFixture) { f.rs.OwnerReferences[0].UID = "old-deployment" }},
		{"wrong selector", func(f *serviceRouteFixture) { f.service.Spec.Selector = serviceRouteSelector(f.gs, "gameplane-game") }},
		{"wrong advertised port", func(f *serviceRouteFixture) { f.service.Spec.Ports[0].Port++ }},
		{"wrong backend port", func(f *serviceRouteFixture) { f.v4.Ports[0].Port = ptr.To(int32(12345)) }},
		{"wrong backend protocol", func(f *serviceRouteFixture) { f.v4.Ports[1].Protocol = ptr.To(corev1.ProtocolTCP) }},
		{"missing family", func(f *serviceRouteFixture) { f.v6.Labels[discoveryv1.LabelServiceName] = "world-game-direct" }},
		{"empty slice", func(f *serviceRouteFixture) { f.v4.Endpoints = nil }},
		{"deleting slice", func(f *serviceRouteFixture) {
			f.v4.Finalizers = []string{"hold"}
			f.v4.DeletionTimestamp = ptr.To(metav1.Now())
		}},
		{"mixed backends", func(f *serviceRouteFixture) {
			game := f.v6.Endpoints[0].DeepCopy()
			game.TargetRef.UID = "game-pod"
			f.v6.Endpoints = append(f.v6.Endpoints, *game)
		}},
		{"unready endpoint", func(f *serviceRouteFixture) { f.v4.Endpoints[0].Conditions.Ready = ptr.To(false) }},
		{"terminating endpoint", func(f *serviceRouteFixture) { f.v6.Endpoints[0].Conditions.Terminating = ptr.To(true) }},
		{"stale Pod IP", func(f *serviceRouteFixture) { f.v4.Endpoints[0].Addresses = []string{"10.0.0.9"} }},
		{"stale Pod UID", func(f *serviceRouteFixture) { f.pod.UID = "new-pod" }},
		{"pre-upgrade sentinel", func(f *serviceRouteFixture) { f.pod.Spec.Containers[0].ReadinessProbe = nil }},
		{"wrong listener set", func(f *serviceRouteFixture) { f.pod.Spec.Containers[0].Env[0].Value = "25565:TCP:minecraft" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newServiceRouteFixture()
			if tc.change != nil {
				tc.change(f)
			}
			got, err := f.reconciler(t).sentinelRouteReady(t.Context(), f.gs, f.tmpl)
			if err != nil || got != (tc.change == nil) {
				t.Fatalf("route ready=%v, err=%v", got, err)
			}
		})
	}
}

func TestGameRouteChecksStatefulSetOwnership(t *testing.T) {
	f := newServiceRouteFixture()
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: f.gs.Name, Namespace: f.gs.Namespace, UID: "statefulset", OwnerReferences: f.dep.OwnerReferences}}
	f.pod.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}
	f.pod.Labels = serviceRouteSelector(f.gs, "gameplane-game")
	f.service.Spec.Selector = serviceRouteSelector(f.gs, "gameplane-game")
	game := corev1.Container{Name: gameContainerName}
	for _, port := range f.tmpl.Spec.Ports {
		game.Ports = append(game.Ports, corev1.ContainerPort{Name: port.Name, ContainerPort: port.ContainerPort, Protocol: port.Protocol})
	}
	f.pod.Spec.Containers = []corev1.Container{game}
	for _, current := range []bool{true, false} {
		if !current {
			ss.UID = "replacement"
		}
		if ready, err := f.reconciler(t, ss).gameRouteReady(t.Context(), f.gs, f.tmpl); err != nil || ready != current {
			t.Fatalf("StatefulSet current=%v, route ready=%v, err=%v", current, ready, err)
		}
	}
}

func TestSurplusEmptySliceContributesNoRoutes(t *testing.T) {
	f := newServiceRouteFixture()
	empty := f.v6.DeepCopy()
	empty.Name, empty.UID = "empty", "empty"
	empty.Endpoints, empty.Ports = nil, nil
	if ready, err := f.reconciler(t, empty).sentinelRouteReady(t.Context(), f.gs, f.tmpl); err != nil || !ready {
		t.Fatalf("valid dual stack route with an extra empty slice: ready=%v, err=%v", ready, err)
	}
}

func TestUnreadyEndpointOnlyBlocksIfItCanStillReceiveTraffic(t *testing.T) {
	f := newServiceRouteFixture()
	oldGame := f.v4.Endpoints[0].DeepCopy()
	oldGame.TargetRef.UID = "old-game-pod"
	oldGame.Conditions.Ready = ptr.To(false)
	oldGame.Conditions.Serving = ptr.To(true)
	f.v4.Endpoints = append(f.v4.Endpoints, *oldGame)
	for _, terminating := range []bool{false, true} {
		f.v4.Endpoints[1].Conditions.Terminating = ptr.To(terminating)
		ready, err := f.reconciler(t).sentinelRouteReady(t.Context(), f.gs, f.tmpl)
		if err != nil || ready == terminating {
			t.Fatalf("old game endpoint terminating=%v, route ready=%v, err=%v", terminating, ready, err)
		}
	}
}

func TestSentinelListenerWaitReportsBlocker(t *testing.T) {
	for _, reason := range []string{"Unschedulable", "ImagePullBackOff", "FailedCreate"} {
		f := newServiceRouteFixture()
		f.pod.Status.Phase = corev1.PodPending
		switch reason {
		case "Unschedulable":
			f.pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: reason, Message: "no eligible worker"}}
		case "ImagePullBackOff":
			f.pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "sentinel", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}}}
		case "FailedCreate":
			f.dep.Status.Conditions = []appsv1.DeploymentCondition{{Type: appsv1.DeploymentReplicaFailure, Status: corev1.ConditionTrue, Reason: reason, Message: "exceeded quota"}}
		}
		ready, detail, err := f.reconciler(t).sentinelListenersReady(t.Context(), f.gs, f.tmpl)
		if ready || err != nil || !strings.Contains(detail, reason) {
			t.Fatalf("reason %s, ready=%v detail=%q err=%v", reason, ready, detail, err)
		}
	}
}
