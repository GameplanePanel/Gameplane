package controller

import (
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestServiceWakeKeepsSentinelWhileLimitedGameLoads(t *testing.T) {
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "loading", Namespace: "games", UID: "server"}}
	gs.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true}
	gs.Annotations = map[string]string{wakeStartEpisodeAnnotation: time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)}
	tmpl := singlePortTemplate(true, "generic")
	tmpl.Spec.Capabilities = &gameplanev1alpha1.CapabilitiesSpec{Players: &gameplanev1alpha1.PlayerActionsSpec{
		Query: &gameplanev1alpha1.PlayerQuerySpec{Protocol: "a2s", Port: 27015},
	}}
	ss := wipeStoppedSet(gs)
	*ss.Spec.Replicas = 1
	ss.Status.Replicas, ss.Status.ReadyReplicas = 1, 1
	waker := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-waker", Namespace: gs.Namespace, OwnerReferences: ss.OwnerReferences}}
	start := metav1.NewTime(time.Now().Add(-10 * time.Second))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace, UID: "current-game",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: gameContainerName}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: gameContainerName, Ready: true, ContainerID: "containerd://game",
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: start}}}}},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).WithStatusSubresource(gs).WithObjects(gs, ss, waker, pod).Build()
	for _, limit := range []int{1, 0} {
		r := &GameServerReconciler{Client: c, APIReader: c, WakeStartLimit: limit}
		plan, err := r.planSentinel(t.Context(), gs, tmpl, idleAwake)
		if err != nil || plan.wantSentinel != (limit > 0) || plan.routeToSentinel != (limit > 0) {
			t.Fatalf("wake limit=%d, ready StatefulSet without a qualified game: plan=%+v, err=%v", limit, plan, err)
		}
	}
	sample := metav1.Now()
	if err := c.Get(t.Context(), client.ObjectKeyFromObject(gs), gs); err != nil {
		t.Fatal(err)
	}
	gs.Status.Agent = &gameplanev1alpha1.AgentStatus{PlayersOnline: idlePtr(int32(0)), LastHeartbeat: &sample,
		PlayerQuery: &gameplanev1alpha1.PlayerQueryObservation{PodUID: string(pod.UID), ObservedAt: sample}}
	if err := c.Status().Update(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	r := &GameServerReconciler{Client: c, APIReader: c, WakeStartLimit: 1}
	plan, err := r.planSentinel(t.Context(), gs, tmpl, idleAwake)
	if err != nil || plan.wantSentinel || plan.routeToSentinel {
		t.Fatalf("game answered the current Pod's A2S query: plan=%+v, err=%v", plan, err)
	}
}

// singlePortTemplate builds a GameTemplate with one port, letting each case
// control whether it's advertised and what wakeProtocol it declares.
func singlePortTemplate(advertise bool, wakeProtocol string) *gameplanev1alpha1.GameTemplate {
	return &gameplanev1alpha1.GameTemplate{
		Spec: gameplanev1alpha1.GameTemplateSpec{
			Ports: []gameplanev1alpha1.GamePort{{
				Name:          "game",
				ContainerPort: 25565,
				Protocol:      corev1.ProtocolTCP,
				Advertise:     advertise,
				WakeProtocol:  wakeProtocol,
			}},
		},
	}
}

// TestWakeOnConnectEligible covers the eligibility gate shared by the
// sentinel Deployment (reconcileSentinel, via planSentinel) and the
// game-direct Service (reconcileGameDirectServiceFromTemplate). It used to
// be tested only indirectly, through envtest subtests that called
// reconcileSentinel with an idleState and asserted on the resulting K8s
// object — this is the fast, deterministic equivalent of those eligibility
// cases (armed/disarmed, wakeProtocol: none), pulled out as a pure-function
// table test the same way gameserver_idle_test.go tests idleDecide.
func TestWakeOnConnectEligible(t *testing.T) {
	cases := []struct {
		name string
		idle *gameplanev1alpha1.IdleSpec
		tmpl *gameplanev1alpha1.GameTemplate
		want bool
	}{
		{
			name: "armed with a wakeable advertised port",
			idle: &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true},
			tmpl: singlePortTemplate(true, "minecraft"),
			want: true,
		},
		{
			name: "idle spec unset",
			idle: nil,
			tmpl: singlePortTemplate(true, "minecraft"),
			want: false,
		},
		{
			name: "idle policy disabled",
			idle: &gameplanev1alpha1.IdleSpec{Enabled: false, WakeOnConnect: true},
			tmpl: singlePortTemplate(true, "minecraft"),
			want: false,
		},
		{
			name: "wakeOnConnect not armed",
			idle: &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: false},
			tmpl: singlePortTemplate(true, "minecraft"),
			want: false,
		},
		{
			name: "every advertised port has wakeProtocol none",
			idle: &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true},
			tmpl: singlePortTemplate(true, "none"),
			want: false,
		},
		{
			name: "wakeable port exists but is not advertised",
			idle: &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true},
			tmpl: singlePortTemplate(false, "minecraft"),
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gs := &gameplanev1alpha1.GameServer{
				Spec: gameplanev1alpha1.GameServerSpec{Idle: tc.idle},
			}
			if got := wakeOnConnectEligible(gs, tc.tmpl); got != tc.want {
				t.Errorf("wakeOnConnectEligible() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestBuildSentinelPortConfig covers the PORTS_CONFIG env var building logic.
// It exercises the fix for the index-based separator bug: when the first
// advertised port is not at index 0, the old code would produce a leading comma.
func TestBuildSentinelPortConfig(t *testing.T) {
	cases := []struct {
		name string
		tmpl *gameplanev1alpha1.GameTemplate
		want string
	}{
		{
			name: "advertised port first",
			tmpl: &gameplanev1alpha1.GameTemplate{
				Spec: gameplanev1alpha1.GameTemplateSpec{
					Ports: []gameplanev1alpha1.GamePort{{
						Name:          "game",
						ContainerPort: 25565,
						Protocol:      corev1.ProtocolTCP,
						Advertise:     true,
						WakeProtocol:  "minecraft",
					}},
				},
			},
			want: "25565:TCP:minecraft",
		},
		{
			name: "non-advertised port first, advertised port second (the bug)",
			tmpl: &gameplanev1alpha1.GameTemplate{
				Spec: gameplanev1alpha1.GameTemplateSpec{
					Ports: []gameplanev1alpha1.GamePort{
						{
							Name:          "rcon",
							ContainerPort: 25575,
							Protocol:      corev1.ProtocolTCP,
							Advertise:     false,
							WakeProtocol:  "none",
						},
						{
							Name:          "game",
							ContainerPort: 25565,
							Protocol:      corev1.ProtocolTCP,
							Advertise:     true,
							WakeProtocol:  "minecraft",
						},
					},
				},
			},
			want: "25565:TCP:minecraft",
		},
		{
			name: "multiple advertised ports with non-advertised ports interleaved",
			tmpl: &gameplanev1alpha1.GameTemplate{
				Spec: gameplanev1alpha1.GameTemplateSpec{
					Ports: []gameplanev1alpha1.GamePort{
						{
							Name:          "rcon",
							ContainerPort: 25575,
							Protocol:      corev1.ProtocolTCP,
							Advertise:     false,
							WakeProtocol:  "none",
						},
						{
							Name:          "game",
							ContainerPort: 25565,
							Protocol:      corev1.ProtocolTCP,
							Advertise:     true,
							WakeProtocol:  "minecraft",
						},
						{
							Name:          "query",
							ContainerPort: 25566,
							Protocol:      corev1.ProtocolUDP,
							Advertise:     false,
							WakeProtocol:  "none",
						},
						{
							Name:          "listeningport",
							ContainerPort: 19133,
							Protocol:      corev1.ProtocolUDP,
							Advertise:     true,
							WakeProtocol:  "generic",
						},
					},
				},
			},
			want: "25565:TCP:minecraft,19133:UDP:generic",
		},
		{
			name: "all ports non-advertised",
			tmpl: &gameplanev1alpha1.GameTemplate{
				Spec: gameplanev1alpha1.GameTemplateSpec{
					Ports: []gameplanev1alpha1.GamePort{
						{
							Name:          "rcon",
							ContainerPort: 25575,
							Protocol:      corev1.ProtocolTCP,
							Advertise:     false,
							WakeProtocol:  "none",
						},
					},
				},
			},
			want: "",
		},
		{
			name: "advertised port with empty Protocol (defaults to TCP)",
			tmpl: &gameplanev1alpha1.GameTemplate{
				Spec: gameplanev1alpha1.GameTemplateSpec{
					Ports: []gameplanev1alpha1.GamePort{
						{
							Name:          "game",
							ContainerPort: 25565,
							Protocol:      "",
							Advertise:     true,
							WakeProtocol:  "minecraft",
						},
					},
				},
			},
			want: "25565:TCP:minecraft",
		},
		{
			name: "wakeProtocol value is carried through correctly",
			tmpl: &gameplanev1alpha1.GameTemplate{
				Spec: gameplanev1alpha1.GameTemplateSpec{
					Ports: []gameplanev1alpha1.GamePort{
						{
							Name:          "game",
							ContainerPort: 7777,
							Protocol:      corev1.ProtocolUDP,
							Advertise:     true,
							WakeProtocol:  "valheim",
						},
					},
				},
			},
			want: "7777:UDP:valheim",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildSentinelPortConfig(tc.tmpl)
			if got != tc.want {
				t.Errorf("buildSentinelPortConfig() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestSentinelShutdownSettings pins the F-179 drain wiring: in the
// Service-backed expose modes the waker pod's grace period must outlast
// the sentinel's shutdown drain, so a handed-through session survives the
// waker being deleted when the game pod goes Ready; in Hostport mode there
// is no drain and the pod releases the host port promptly.
func TestSentinelShutdownSettings(t *testing.T) {
	for _, expose := range []string{"ClusterIP", "NodePort", "LoadBalancer", ""} {
		gs := &gameplanev1alpha1.GameServer{}
		gs.Spec.Networking.Expose = expose
		drain, grace := sentinelShutdownSettings(gs)
		if drain != sentinelShutdownDrainTimeout {
			t.Errorf("expose=%q: drain = %v, want %v", expose, drain, sentinelShutdownDrainTimeout)
		}
		if time.Duration(grace)*time.Second <= drain {
			t.Errorf("expose=%q: grace %ds does not outlast drain %v", expose, grace, drain)
		}
	}

	gs := &gameplanev1alpha1.GameServer{}
	gs.Spec.Networking.Expose = "Hostport"
	drain, grace := sentinelShutdownSettings(gs)
	if drain != 0 {
		t.Errorf("Hostport: drain = %v, want 0", drain)
	}
	if grace != 30 {
		t.Errorf("Hostport: grace = %ds, want 30s", grace)
	}
}
