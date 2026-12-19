package controller

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// ownerMovePod is a pod whose game container runs as uid (nil: image
// default) and whose agent carries args.
func ownerMovePod(uid *int64, args ...string) *corev1.PodSpec {
	game := corev1.Container{Name: gameContainerName}
	if uid != nil {
		game.SecurityContext = &corev1.SecurityContext{RunAsUser: uid}
	}
	return &corev1.PodSpec{Containers: []corev1.Container{game, {Name: "agent", Args: args}}}
}

func agentArgs(pod *corev1.PodSpec) []string {
	return podContainerNamed(pod, "agent").Args
}

func TestApplyAgentOwnerMove(t *testing.T) {
	chown := "--chown-uid=2000"
	t.Run("uid change on a refresh names the old uid", func(t *testing.T) {
		pod := ownerMovePod(ptrTo(int64(2000)), chown)
		applyAgentOwnerMove(pod, ownerMovePod(ptrTo(int64(1000))), true)
		if !slices.Equal(agentArgs(pod), []string{chown, "--chown-from-uid=1000"}) {
			t.Fatalf("args = %v", agentArgs(pod))
		}
	})
	t.Run("same uid, unknown or root old uid adds nothing", func(t *testing.T) {
		for _, old := range []*int64{ptrTo(int64(2000)), nil, ptrTo(int64(0))} {
			pod := ownerMovePod(ptrTo(int64(2000)), chown)
			applyAgentOwnerMove(pod, ownerMovePod(old), true)
			if !slices.Equal(agentArgs(pod), []string{chown}) {
				t.Fatalf("old %v: args = %v", old, agentArgs(pod))
			}
		}
	})
	t.Run("without chown nothing is added", func(t *testing.T) {
		pod := ownerMovePod(ptrTo(int64(2000)))
		applyAgentOwnerMove(pod, ownerMovePod(ptrTo(int64(1000))), true)
		if len(agentArgs(pod)) != 0 {
			t.Fatalf("args = %v", agentArgs(pod))
		}
	})
	t.Run("a running workload keeps the flag it started with", func(t *testing.T) {
		pod := ownerMovePod(ptrTo(int64(2000)), chown)
		applyAgentOwnerMove(pod, ownerMovePod(ptrTo(int64(2000)), chown, "--chown-from-uid=1000"), false)
		if !slices.Equal(agentArgs(pod), []string{chown, "--chown-from-uid=1000"}) {
			t.Fatalf("args = %v", agentArgs(pod))
		}
		pod = ownerMovePod(ptrTo(int64(2000)), chown)
		applyAgentOwnerMove(pod, &corev1.PodSpec{}, false)
		if !slices.Equal(agentArgs(pod), []string{chown}) {
			t.Fatalf("no prior agent: args = %v", agentArgs(pod))
		}
	})
	t.Run("pod without agent is left alone", func(_ *testing.T) {
		pod := &corev1.PodSpec{}
		applyAgentOwnerMove(pod, ownerMovePod(ptrTo(int64(1000))), true)
	})
}
