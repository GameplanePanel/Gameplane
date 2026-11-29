package controller

import (
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestWakeStartupRequiresCurrentGameEvidence(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	started := metav1.NewTime(now.Add(-10 * time.Second))
	sample := metav1.NewTime(now.Add(-2 * time.Second))
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "game", Namespace: "games", UID: "gs"}}
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "ss",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))}},
		Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(int32(1))}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace, UID: "pod",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: gameContainerName}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: gameContainerName, Ready: true, ContainerID: "containerd://game",
				State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}}}}}}
	agent := &gameplanev1alpha1.AgentStatus{LastHeartbeat: &sample, PlayersOnline: ptr.To(int32(0)),
		PlayerQuery: &gameplanev1alpha1.PlayerQueryObservation{PodUID: string(pod.UID), ObservedAt: sample}}
	since := now.Add(-15 * time.Second)
	for _, tc := range []struct {
		name   string
		change func(*corev1.Pod, *gameplanev1alpha1.AgentStatus)
		want   bool
	}{
		{"native empty game", nil, true},
		{"missing game status", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses = nil
		}, false},
		{"missing game container", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Spec.Containers[0].Name = "agent"
		}, false},
		{"container clock ahead of controller", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(now.Add(time.Hour))
		}, false},
		{"Kubernetes ready without query", func(_ *corev1.Pod, a *gameplanev1alpha1.AgentStatus) { a.PlayerQuery = nil }, false},
		{"old pod", func(_ *corev1.Pod, a *gameplanev1alpha1.AgentStatus) { a.PlayerQuery.PodUID = "previous" }, false},
		{"old process", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses[0].State.Running.StartedAt = sample
		}, false},
		{"fresh query after cancelled sleep", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(since.Add(-time.Minute))
		}, true},
		{"query before cancelled sleep", func(p *corev1.Pod, a *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(since.Add(-time.Minute))
			a.PlayerQuery.ObservedAt = metav1.NewTime(since.Add(-time.Second))
			a.LastHeartbeat = &a.PlayerQuery.ObservedAt
		}, false},
		{"same episode second", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(since)
		}, true},
		{"stale sample", func(p *corev1.Pod, a *gameplanev1alpha1.AgentStatus) {
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(now.Add(-3 * time.Minute))
			a.PlayerQuery.ObservedAt = metav1.NewTime(now.Add(-2 * time.Minute))
			a.LastHeartbeat = &a.PlayerQuery.ObservedAt
		}, false},
		{"later heartbeat without provenance", func(_ *corev1.Pod, a *gameplanev1alpha1.AgentStatus) { a.LastHeartbeat = &started }, false},
		{"new StatefulSet", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) { p.OwnerReferences[0].UID = "previous" }, false},
		{"explicit probe", func(p *corev1.Pod, a *gameplanev1alpha1.AgentStatus) {
			p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{}
			a.PlayerQuery = nil
		}, true},
		{"continuous probe after cancelled sleep", func(p *corev1.Pod, a *gameplanev1alpha1.AgentStatus) {
			p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{}
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(since.Add(-time.Minute))
			p.Status.Conditions[0].LastTransitionTime = metav1.NewTime(since.Add(-time.Second))
			a.PlayerQuery = nil
		}, true},
		{"ready condition from older process", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{}
			p.Status.ContainerStatuses[0].State.Running.StartedAt = metav1.NewTime(since.Add(-time.Minute))
			p.Status.Conditions[0].LastTransitionTime = metav1.NewTime(since.Add(-2 * time.Minute))
		}, false},
		{"native query before explicit probe passes", func(p *corev1.Pod, _ *gameplanev1alpha1.AgentStatus) {
			p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{}
			p.Status.ContainerStatuses[0].Ready = false
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, server := pod.DeepCopy(), gs.DeepCopy()
			server.Status.Agent = agent.DeepCopy()
			if tc.change != nil {
				tc.change(p, server.Status.Agent)
			}
			reader := fake.NewClientBuilder().WithScheme(wipeScheme(t)).WithObjects(ss, p, server).Build()
			// Every caller has an earlier successful query in its cache. Only
			// the native observation still visible in the live API can qualify.
			cached := gs.DeepCopy()
			cached.Status.Agent = agent.DeepCopy()
			got, err := qualifiedGameStartup(t.Context(), reader, cached, since.Add(300*time.Millisecond))
			if err != nil || got != tc.want {
				t.Fatalf("qualifiedGameStartup = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

func TestWakeReadinessFencesCachedEpisodeAfterNewSleep(t *testing.T) {
	r, server, _ := revisionFixture(t)
	ctx := t.Context()
	cached := server.DeepCopy()
	server.Annotations[IdleAsleepSinceAnnotation] = time.Now().UTC().Format(time.RFC3339Nano)
	if err := r.Update(ctx, server); err != nil {
		t.Fatal(err)
	}
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: server.Name, Namespace: server.Namespace, UID: "ss",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(server, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))}},
		Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(int32(1))}}
	if err := r.Create(ctx, ss); err != nil {
		t.Fatal(err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: server.Name + "-0", Namespace: server.Namespace, UID: "still-serving",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: gameContainerName, ReadinessProbe: &corev1.Probe{}}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			ContainerStatuses: []corev1.ContainerStatus{{Name: gameContainerName, Ready: true, ContainerID: "previous", State: corev1.ContainerState{
				Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(time.Now().Add(-time.Minute))}}}}}}
	if err := r.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	if ready, err := qualifiedGameStartup(ctx, r.APIReader, cached, time.Now().Add(-time.Hour)); err != nil || ready {
		t.Fatalf("stale wake qualified during the next sleep: %t, %v", ready, err)
	}
}

func TestTemplateStartupSignalRequiresProbeOrQueryableProtocol(t *testing.T) {
	gs := &gameplanev1alpha1.GameServer{}
	tmpl := &gameplanev1alpha1.GameTemplate{}
	tmpl.Spec.RCON = &gameplanev1alpha1.RCONSpec{Protocol: "websocket"}
	players := &gameplanev1alpha1.PlayerActionsSpec{}
	tmpl.Spec.Capabilities = &gameplanev1alpha1.CapabilitiesSpec{Players: players}
	if templateStartupSignalConfigured(gs, tmpl) {
		t.Fatal("RCON without a declared list cannot qualify")
	}
	players.List = &gameplanev1alpha1.PlayerListSpec{Command: "playerlist"}
	if !templateStartupSignalConfigured(gs, tmpl) {
		t.Fatal("declared RCON player list cannot qualify")
	}
	tmpl.Spec.RCON.Protocol = "cli"
	if templateStartupSignalConfigured(gs, tmpl) {
		t.Fatal("stdin-only CLI cannot confirm a game reply")
	}
	players.Query = &gameplanev1alpha1.PlayerQuerySpec{Protocol: "a2s", Port: 2457}
	if !templateStartupSignalConfigured(gs, tmpl) {
		t.Fatal("native UDP game query cannot qualify")
	}
	players.Query = nil
	gs.Spec.Probes = &gameplanev1alpha1.GameProbesSpec{Readiness: &corev1.Probe{}}
	if !templateStartupSignalConfigured(gs, tmpl) {
		t.Fatal("per-server readiness override cannot qualify")
	}
}
