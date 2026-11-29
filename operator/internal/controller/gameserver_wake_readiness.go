package controller

import (
	"context"
	"slices"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const wakeStartupSignalMissing = "configure a game readiness probe, an A2S players.query, or an RCON players.list command to qualify startup"

func templateStartupSignalConfigured(gs *gameplanev1alpha1.GameServer, tmpl *gameplanev1alpha1.GameTemplate) bool {
	if effectiveGameProbes(gs, tmpl).Readiness != nil {
		return true
	}
	caps := tmpl.Spec.Capabilities
	if caps == nil || caps.Players == nil {
		return false
	}
	if query := caps.Players.Query; query != nil {
		return query.Protocol == "a2s" && query.Port > 0 && query.Port <= 65535
	}
	// The CLI transport writes to stdin and cannot read a game reply.
	return templateHasRCON(tmpl) && rconProtocol(tmpl) != "cli" && caps.Players.List != nil && caps.Players.List.Command != ""
}

func gameStartupSignalConfigured(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer) (bool, error) {
	tmpl, err := effectiveGameTemplate(ctx, reader, gs)
	if err != nil {
		return false, err
	}
	return templateStartupSignalConfigured(gs, tmpl), nil
}

// qualifiedGameStartup checks the live game process. A wake that cancels
// sleep during the grace period can keep the same serving process.
func qualifiedGameStartup(ctx context.Context, reader client.Reader, gs *gameplanev1alpha1.GameServer, since time.Time) (bool, error) {
	var ss appsv1.StatefulSet
	if err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &ss); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if gs.UID == "" || ss.UID == "" || !metav1.IsControlledBy(&ss, gs) || !ss.DeletionTimestamp.IsZero() ||
		ss.Spec.Replicas == nil || *ss.Spec.Replicas == 0 || ss.Status.ObservedGeneration < ss.Generation {
		return false, nil
	}
	var pod corev1.Pod
	if err := reader.Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: gs.Name + "-0"}, &pod); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if pod.UID == "" || !metav1.IsControlledBy(&pod, &ss) || !pod.DeletionTimestamp.IsZero() || pod.Status.Phase != corev1.PodRunning || !podReady(&pod) {
		return false, nil
	}
	// The caller may have an informer snapshot from before the agent cleared
	// a failed native query, or before a new stop or sleep began.
	var live gameplanev1alpha1.GameServer
	if err := reader.Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if live.UID != gs.UID || !live.DeletionTimestamp.IsZero() || live.Spec.Suspend ||
		live.Annotations[IdleAsleepSinceAnnotation] != "" || live.Annotations[idleSentinelPreparingAnnotation] != "" ||
		live.Annotations[stopRequestedAtAnnotation] != "" || live.Annotations[wakeStartParkedAnnotation] != "" || live.Annotations[wakeStartEpisodeAnnotation] != gs.Annotations[wakeStartEpisodeAnnotation] {
		return false, nil
	}
	return gameProcessQualified(&pod, live.Status.Agent, since, time.Now()), nil
}

func gameProcessQualified(pod *corev1.Pod, agent *gameplanev1alpha1.AgentStatus, since, now time.Time) bool {
	i := slices.IndexFunc(pod.Status.ContainerStatuses, func(s corev1.ContainerStatus) bool { return s.Name == gameContainerName })
	if i < 0 {
		return false
	}
	game := &pod.Status.ContainerStatuses[i]
	if !game.Ready || game.ContainerID == "" || game.State.Running == nil || game.State.Running.StartedAt.IsZero() {
		return false
	}
	started := game.State.Running.StartedAt.Time
	// kubelet reports StartedAt to whole seconds. An episode can be stamped
	// earlier in that same second with nanosecond precision.
	if started.After(now) || since.After(now) {
		return false
	}
	for _, container := range pod.Spec.Containers {
		if container.Name != gameContainerName {
			continue
		}
		// For games with an explicit readiness probe this process's Ready
		// status is the module's chosen gate, even if RCON answered earlier.
		if container.ReadinessProbe != nil {
			if !started.Before(since.Truncate(time.Second)) {
				return true
			}
			// On a cancelled sleep, the same container may keep passing its
			// probe throughout. Require a Ready transition for this process.
			return slices.ContainsFunc(pod.Status.Conditions, func(c corev1.PodCondition) bool {
				return c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue && !c.LastTransitionTime.Time.Before(started) && !c.LastTransitionTime.After(now)
			})
		}
		if agent == nil || agent.PlayerQuery == nil || agent.LastHeartbeat == nil || agent.PlayersOnline == nil || agent.PlayerQuery.PodUID != string(pod.UID) {
			return false
		}
		observed := agent.PlayerQuery.ObservedAt.Time
		// Kubelet times have second precision. Waiting for a later second
		// excludes a reply from before a same-Pod game-container restart.
		return observed.Equal(agent.LastHeartbeat.Time) && observed.After(started) && !observed.Before(since) && !observed.After(now) && now.Sub(observed) < heartbeatFreshness
	}
	return false
}
