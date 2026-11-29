package controller

import (
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestColdWakeCapacitySurvivesOperatorRestart(t *testing.T) {
	r, first, _ := revisionFixture(t)
	ctx := t.Context()
	r.WakeStartLimit, r.WakeStartNamespace = 1, "panel"
	if err := r.Create(ctx, &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{
		Name: "gameplane-operator", Namespace: r.WakeStartNamespace, UID: "operator",
	}}); err != nil {
		t.Fatal(err)
	}
	first.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true}
	first.Spec.Probes = &gameplanev1alpha1.GameProbesSpec{Readiness: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"check-world"}}}}}
	first.Annotations = map[string]string{IdleAsleepSinceAnnotation: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), IdleWakeRequestedAnnotation: "first-wake"}
	if err := r.Update(ctx, first); err != nil {
		t.Fatal(err)
	}
	second := first.DeepCopy()
	second.ObjectMeta = metav1.ObjectMeta{Namespace: "other-tenant", Name: first.Name, UID: "second",
		Annotations: map[string]string{IdleAsleepSinceAnnotation: first.Annotations[IdleAsleepSinceAnnotation], IdleWakeRequestedAnnotation: "second-wake"}}
	if err := r.Create(ctx, second); err != nil {
		t.Fatal(err)
	}
	if admitted, err := r.reserveWakeStart(ctx, first); err != nil || !admitted {
		t.Fatalf("reserve before operator restart: admitted=%t err=%v", admitted, err)
	}
	// Process dies between the reservation and the annotation patch. The
	// replacement reconciler starts without any process-local wake state.
	restarted := &GameServerReconciler{Client: r.Client, Scheme: r.Scheme, APIReader: r.APIReader, WakeStartLimit: 1, WakeStartNamespace: "panel"}
	state, idle, retry, _, err := restarted.reconcileIdle(ctx, second, true)
	if err != nil || state != idleAsleep || !idle.Asleep || !strings.Contains(idle.Reason, "queued") || retry <= 0 || second.Annotations[IdleWakeCompletedAnnotation] != "" {
		t.Fatalf("second wake skipped the queue or lost its token: state=%d idle=%+v retry=%v err=%v", state, idle, retry, err)
	}
	if _, _, _, _, err := restarted.reconcileIdle(ctx, first, true); err != nil || first.Annotations[IdleWakeCompletedAnnotation] != "first-wake" {
		t.Fatalf("resume first reservation: %v %+v", err, first.Annotations)
	}
	if ok, err := restarted.reserveWakeStart(ctx, second); err != nil || ok {
		t.Fatalf("first start still has no StatefulSet: admitted=%t err=%v", ok, err)
	}
	one := int32(1)
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: first.Name, Namespace: first.Namespace, UID: "ss-uid", OwnerReferences: []metav1.OwnerReference{
		*metav1.NewControllerRef(first, gameplanev1alpha1.GroupVersion.WithKind("GameServer")),
	}}, Spec: appsv1.StatefulSetSpec{Replicas: &one}}
	if err := r.Create(ctx, ss); err != nil {
		t.Fatal(err)
	}
	if state, idle, retry, _, err := restarted.reconcileIdle(ctx, first, true); err != nil || state != idleAwake || idle.Asleep || !strings.Contains(idle.Reason, "waiting for game readiness") || retry <= 0 {
		t.Fatalf("owner did not hold its startup while the game Pod was missing: %+v %v", idle, err)
	}
	if ok, err := restarted.reserveWakeStart(ctx, second); err != nil || ok {
		t.Fatalf("first pod still starting: admitted=%t err=%v", ok, err)
	}
	ss.Status.ObservedGeneration, ss.Status.ReadyReplicas = ss.Generation, 1
	if err := r.Status().Update(ctx, ss); err != nil {
		t.Fatal(err)
	}
	if ok, err := restarted.reserveWakeStart(ctx, second); err != nil || ok {
		t.Fatalf("StatefulSet readiness alone released the startup: admitted=%t err=%v", ok, err)
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: first.Namespace, Name: first.Name + "-0", UID: "game-pod", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: gameContainerName, ReadinessProbe: first.Spec.Probes.Readiness}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}, ContainerStatuses: []corev1.ContainerStatus{{Name: gameContainerName, ContainerID: "containerd://world", Ready: true, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(time.Now().Add(-time.Minute))}}}}}}
	if err := r.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := restarted.reconcileIdle(ctx, first, true); err != nil || first.Annotations[wakeStartQualifiedAnnotation] != first.Annotations[wakeStartEpisodeAnnotation] {
		t.Fatalf("owner did not persist game readiness: %+v %v", first.Annotations, err)
	}
	var released corev1.ConfigMap
	if err := r.Get(ctx, client.ObjectKey{Namespace: "panel", Name: wakeStartsName}, &released); err != nil || len(released.Data) != 0 {
		t.Fatalf("qualifying an owner did not free its reservation: %v %v", released.Data, err)
	}
	state, _, _, _, err = restarted.reconcileIdle(ctx, second, true)
	if err != nil || state != idleAwake || second.Annotations[IdleWakeCompletedAnnotation] != "second-wake" {
		t.Fatalf("queued wake was not admitted after readiness: state=%d err=%v annotations=%v", state, err, second.Annotations)
	}
	var ledger corev1.ConfigMap
	if err := r.Get(ctx, client.ObjectKey{Namespace: "panel", Name: wakeStartsName}, &ledger); err != nil || len(ledger.Data) != 1 || ledger.Data["second"] == "" {
		t.Fatalf("unexpected persisted reservations: %v %v", ledger.Data, err)
	}
	owner := metav1.GetControllerOf(&ledger)
	if owner == nil || owner.UID != "operator" || (owner.BlockOwnerDeletion != nil && *owner.BlockOwnerDeletion) {
		t.Fatalf("wake reservations must be collected without blocking Deployment deletion: %+v", owner)
	}
}

func TestWakeParkingRacesBindingAndFencesReplacement(t *testing.T) {
	for _, bindingWins := range []bool{true, false} {
		r, first, tmpl := revisionFixture(t)
		ctx := t.Context()
		r.WakeStartLimit, r.WakeStartNamespace = 1, "panel"
		since := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		first.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true}
		first.Annotations[wakeStartEpisodeAnnotation] = since
		if err := r.Update(ctx, first); err != nil {
			t.Fatal(err)
		}
		second := first.DeepCopy()
		second.ObjectMeta = metav1.ObjectMeta{Namespace: first.Namespace, Name: "queued", UID: "queued", Annotations: map[string]string{IdleAsleepSinceAnnotation: since, IdleWakeRequestedAnnotation: "request"}}
		dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "gameplane-operator", Namespace: "panel", UID: "deployment"}}
		ledger := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: wakeStartsName, Namespace: "panel", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(dep, appsv1.SchemeGroupVersion.WithKind("Deployment"))}}, Data: map[string]string{string(first.UID): first.Namespace + "/" + first.Name + "@" + since}}
		ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: first.Name, Namespace: first.Namespace, UID: "statefulset", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(first, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))}}, Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(int32(1)), UpdateStrategy: appsv1.StatefulSetUpdateStrategy{Type: appsv1.RollingUpdateStatefulSetStrategyType}}}
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: first.Namespace, Name: first.Name + "-0", UID: "unscheduled", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ss, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}}, Status: corev1.PodStatus{Phase: corev1.PodPending, Conditions: []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable, Message: "no eligible worker"}}}}
		for _, obj := range []client.Object{second, dep, ledger, ss, pod} {
			if err := r.Create(ctx, obj); err != nil {
				t.Fatal(err)
			}
		}
		if _, idle, _, _, err := r.reconcileIdle(ctx, first, true); err != nil || !strings.Contains(idle.Reason, "no eligible worker") || idle.Asleep {
			t.Fatalf("owner did not report why its admitted wake was blocked: %+v %v", idle, err)
		}
		if got, err := r.reserveWakeStart(ctx, second); got || err != nil {
			t.Fatalf("capacity before park: %v %v", got, err)
		}
		if err := r.Get(ctx, client.ObjectKeyFromObject(first), first); err != nil {
			t.Fatal(err)
		}
		if first.Annotations[wakeStartParkedAnnotation] != wakeParkDraining {
			t.Fatalf("no durable park: %v", first.Annotations)
		}
		// Recreate the reconciler; stale positive replica decisions still use
		// the live park, before and after the replacement scheduling gate.
		r = &GameServerReconciler{Client: r.Client, APIReader: r.APIReader, Scheme: r.Scheme, WakeStartLimit: 1, WakeStartNamespace: "panel"}
		advance := func() {
			t.Helper()
			if err := r.reconcileStatefulSet(ctx, first, tmpl, nil, &materializedConfig{}, 1); err != nil {
				t.Fatal(err)
			}
			if err := r.Get(ctx, client.ObjectKeyFromObject(ss), ss); err != nil {
				t.Fatal(err)
			}
		}
		advance()
		if *ss.Spec.Replicas != 1 || ss.Spec.UpdateStrategy.Type != appsv1.OnDeleteStatefulSetStrategyType || len(ss.Spec.Template.Spec.SchedulingGates) != 1 {
			t.Fatalf("did not fence replacement: %+v", ss.Spec)
		}
		if bindingWins {
			pod.Spec.NodeName = "recovered-worker"
			if err := r.Update(ctx, pod); err != nil {
				t.Fatal(err)
			}
		}
		advance()
		if bindingWins {
			if err := r.Get(ctx, client.ObjectKeyFromObject(first), first); err != nil {
				t.Fatal(err)
			}
			if first.Annotations[wakeStartParkedAnnotation] != "" || *ss.Spec.Replicas != 1 {
				t.Fatal("withdrew an already-bound game")
			}
			if err := r.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil || pod.Spec.NodeName != "recovered-worker" {
				t.Fatalf("bound pod lost: %v", err)
			}
			if got, err := r.reserveWakeStart(ctx, second); got || err != nil {
				t.Fatalf("released bound startup: %v %v", got, err)
			}
			continue
		}
		if err := r.Get(ctx, client.ObjectKeyFromObject(pod), pod); !apierrors.IsNotFound(err) {
			t.Fatalf("original pending pod survived: %v", err)
		}
		replacement := pod.DeepCopy()
		replacement.UID = "gated-replacement"
		replacement.ResourceVersion = ""
		replacement.Spec.SchedulingGates = ss.Spec.Template.Spec.SchedulingGates
		if err := r.Create(ctx, replacement); err != nil {
			t.Fatal(err)
		}
		advance()
		if *ss.Spec.Replicas != 0 || ss.Annotations[wakeStartParkedAnnotation] != since {
			t.Fatal("stale positive replica decision escaped its fence")
		}
		if got, err := r.reserveWakeStart(ctx, second); got || err != nil {
			t.Fatalf("released before the replacement drained: %v %v", got, err)
		}
		if err := r.Delete(ctx, replacement); err != nil {
			t.Fatal(err)
		}
		if got, err := r.reserveWakeStart(ctx, second); !got || err != nil {
			t.Fatalf("placeable contender did not take drained slot: %v %v", got, err)
		}
		state, idle, retry, _, err := r.reconcileIdle(ctx, first, true)
		if err != nil || state != idleAsleep || !strings.Contains(idle.Reason, "parked") || !strings.Contains(idle.Reason, "no eligible worker") || retry <= 0 {
			t.Fatalf("parked request lost after release: %+v %v", idle, err)
		}
		if until, err := time.Parse(time.RFC3339Nano, first.Annotations[wakeStartParkedAnnotation]); err != nil || !until.After(time.Now()) {
			t.Fatalf("parked request immediately resumed: %v %v", until, err)
		}
		if state, idle, retry, _, err := r.reconcileIdle(ctx, first, true); err != nil || state != idleAsleep || retry <= 0 || !strings.Contains(idle.Reason, "will retry") {
			t.Fatalf("parked owner did not respect its retry time: %+v %v", idle, err)
		}
		if err := r.Delete(ctx, second); err != nil {
			t.Fatal(err)
		}
		first.Spec.Probes = &gameplanev1alpha1.GameProbesSpec{Readiness: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{}}}}
		first.Annotations[wakeStartParkedAnnotation] = time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
		if err := r.Update(ctx, first); err != nil {
			t.Fatal(err)
		}
		if state, idle, _, _, err := r.reconcileIdle(ctx, first, true); err != nil || state != idleAwake || first.Annotations[wakeStartParkedAnnotation] != "" || first.Annotations[wakeStartEpisodeAnnotation] != since {
			t.Fatalf("parked owner lost its original wake after the other owner left: %+v %v", idle, err)
		}
		advance()
		if *ss.Spec.Replicas != 1 || ss.Spec.UpdateStrategy.Type != appsv1.RollingUpdateStatefulSetStrategyType || len(ss.Spec.Template.Spec.SchedulingGates) != 0 || ss.Annotations[wakeParkStrategyAnnotation] != "" {
			t.Fatalf("resumed game inherited the parking fence: %+v", ss.Spec)
		}
	}
}

func TestWakeWithoutStartupSignalKeepsRequestAndUsesNoSlot(t *testing.T) {
	r, gs, _ := revisionFixture(t)
	r.WakeStartLimit, r.WakeStartNamespace = 1, "panel"
	gs.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true}
	gs.Annotations[IdleAsleepSinceAnnotation] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	gs.Annotations[IdleWakeRequestedAnnotation] = "wake"
	if err := r.Update(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	state, idle, _, _, err := r.reconcileIdle(t.Context(), gs, false)
	if err != nil || state != idleAsleep || idle.Reason != wakeStartupSignalMissing || gs.Annotations[IdleWakeCompletedAnnotation] != "" {
		t.Fatalf("unqualified wake admitted: %+v %v", idle, err)
	}
	if err := r.Get(t.Context(), client.ObjectKey{Namespace: "panel", Name: wakeStartsName}, &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
		t.Fatalf("unqualified wake created a reservation: %v", err)
	}
}

func TestParkedWakeHonorsPowerAndLimitChanges(t *testing.T) {
	for _, change := range []string{"suspend", "disable idle", "unlimited"} {
		t.Run(change, func(t *testing.T) {
			r, gs, _ := revisionFixture(t)
			r.WakeStartLimit = 1
			since := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
			gs.Annotations[wakeStartEpisodeAnnotation] = since
			gs.Annotations[IdleAsleepSinceAnnotation] = since
			gs.Annotations[wakeStartParkedAnnotation] = wakeParkDraining
			gs.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true}
			switch change {
			case "suspend":
				gs.Spec.Suspend = true
			case "disable idle":
				gs.Spec.Idle.Enabled = false
			case "unlimited":
				r.WakeStartLimit = 0
			}
			if err := r.Update(t.Context(), gs); err != nil {
				t.Fatal(err)
			}
			state, _, _, _, err := r.reconcileIdle(t.Context(), gs, false)
			if err != nil || state != idleAwake || gs.Annotations[wakeStartParkedAnnotation] != "" || gs.Annotations[IdleAsleepSinceAnnotation] != "" || gs.Spec.Suspend != (change == "suspend") {
				t.Fatalf("power change lost or park retained: %+v %v", gs, err)
			}
		})
	}
}

func TestStoppedWakeHoldsCapacityThroughPodDrain(t *testing.T) {
	r, gs, _ := revisionFixture(t)
	ctx := t.Context()
	since := time.Now().UTC().Format(time.RFC3339Nano)
	episode := gs.Namespace + "/" + gs.Name + "@" + since
	gs.Spec.Suspend = true
	gs.Annotations[wakeStartEpisodeAnnotation] = since
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	assertInUse := func(want bool) {
		t.Helper()
		got, err := r.wakeStartInUse(ctx, string(gs.UID), episode, &wakeWithdrawal{})
		if err != nil || got != want {
			t.Fatalf("slot in use = %v, %v; want %v", got, err, want)
		}
	}
	assertInUse(true) // no workload yet to fence the start
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "workload",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))}},
		Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(int32(1))}}
	if err := r.Create(ctx, ss); err != nil {
		t.Fatal(err)
	}
	assertInUse(true)
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: gs.Name + "-0", Namespace: gs.Namespace}}
	if err := r.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	*ss.Spec.Replicas = 0
	if err := r.Update(ctx, ss); err != nil {
		t.Fatal(err)
	}
	assertInUse(true)
	if err := r.Delete(ctx, pod); err != nil {
		t.Fatal(err)
	}
	assertInUse(false)
}

func TestLegacyWakeUsesExistingReadyContractWithoutGameSignal(t *testing.T) {
	r, gs, _ := revisionFixture(t)
	ctx := t.Context()
	gs.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true}
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	since := time.Now().UTC().Format(time.RFC3339Nano)
	episode := gs.Namespace + "/" + gs.Name + "@" + since
	ss := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: gs.Name, Namespace: gs.Namespace, UID: "workload",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))}},
		Spec: appsv1.StatefulSetSpec{Replicas: ptr.To(int32(1))}}
	if err := r.Create(ctx, ss); err != nil {
		t.Fatal(err)
	}
	if used, err := r.wakeStartInUse(ctx, string(gs.UID), episode, &wakeWithdrawal{}); err != nil || !used {
		t.Fatalf("legacy startup freed its slot early: %t, %v", used, err)
	}
	ss.Status.ReadyReplicas = 1
	if err := r.Status().Update(ctx, ss); err != nil {
		t.Fatal(err)
	}
	if used, err := r.wakeStartInUse(ctx, string(gs.UID), episode, &wakeWithdrawal{}); err != nil || used {
		t.Fatalf("legacy startup stranded the slot after readiness: %t, %v", used, err)
	}
}

func TestHostportWakeWaitsForRecordedWorkerWithoutReserving(t *testing.T) {
	r, gs, _ := revisionFixture(t)
	ctx := t.Context()
	r.WakeStartLimit, r.WakeStartNamespace = 1, "panel"
	gs.Spec.Idle = &gameplanev1alpha1.IdleSpec{Enabled: true, WakeOnConnect: true}
	gs.Spec.Networking.Expose = "Hostport"
	gs.Spec.Probes = &gameplanev1alpha1.GameProbesSpec{Readiness: &corev1.Probe{}}
	gs.Annotations[IdleAsleepSinceAnnotation] = time.Now().UTC().Format(time.RFC3339Nano)
	gs.Annotations[IdleWakeRequestedAnnotation] = "wake"
	gs.Annotations[hostportNodeAnnotation], gs.Annotations[hostportNodeUIDAnnotation] = "worker", "node"
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	check := func() {
		t.Helper()
		state, idle, retry, _, err := r.reconcileIdle(ctx, gs, false)
		if err != nil || state != idleAsleep || !strings.Contains(idle.Reason, "Hostport endpoint node") || retry <= 0 || gs.Annotations[IdleWakeCompletedAnnotation] != "" {
			t.Fatalf("Hostport wake advanced without its worker: %+v %v", idle, err)
		}
	}
	check()
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "worker", UID: "node"},
		Spec: corev1.NodeSpec{Unschedulable: true}, Status: corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}}}}
	if err := r.Create(ctx, node); err != nil {
		t.Fatal(err)
	}
	check()
	node.Spec.Unschedulable = false
	if err := r.Update(ctx, node); err != nil {
		t.Fatal(err)
	}
	if reason, err := r.wakeHostportBlocked(ctx, gs); err != nil || reason != "" {
		t.Fatalf("recorded worker recovered but wake remains blocked: %q %v", reason, err)
	}
}
