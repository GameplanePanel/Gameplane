package controller

import (
	"slices"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// ownerMoveInitPod is a pod whose agent runs the chown binary with args and
// that already has a config-init container.
func ownerMoveInitPod(args ...string) *corev1.PodSpec {
	uid := agentID
	return &corev1.PodSpec{
		InitContainers: []corev1.Container{{Name: securityConfigInitContainerName}},
		Containers: []corev1.Container{{Name: gameContainerName}, {
			Name:            "agent",
			Image:           "agent:1",
			ImagePullPolicy: corev1.PullIfNotPresent,
			Command:         []string{agentChownCommand},
			Args:            args,
			SecurityContext: &corev1.SecurityContext{RunAsUser: &uid, Capabilities: &corev1.Capabilities{Add: []corev1.Capability{"CHOWN"}}},
			VolumeMounts:    []corev1.VolumeMount{{Name: "data", MountPath: "/srv"}},
		}},
	}
}

func initNames(pod *corev1.PodSpec) []string {
	var names []string
	for _, c := range pod.InitContainers {
		names = append(names, c.Name)
	}
	return names
}

func TestApplyAgentOwnerMoveInit(t *testing.T) {
	moving := []string{"--tls-cert=/c", "--data-root=/srv", "--chown-uid=2000", "--chown-gid=2000", "--chown-from-uid=1000"}
	t.Run("a start after a uid change runs the move first", func(t *testing.T) {
		pod := ownerMoveInitPod(moving...)
		applyAgentOwnerMoveInit(pod, &corev1.PodSpec{}, true)
		if !slices.Equal(initNames(pod), []string{agentOwnerMoveInitName, securityConfigInitContainerName}) {
			t.Fatalf("init containers = %v", initNames(pod))
		}
		move := pod.InitContainers[0]
		want := []string{"--hand-over-only", "--data-root=/srv", "--chown-uid=2000", "--chown-gid=2000", "--chown-from-uid=1000"}
		if !slices.Equal(move.Args, want) {
			t.Fatalf("args = %v, want %v", move.Args, want)
		}
		if move.Image != "agent:1" || !slices.Equal(move.Command, []string{agentChownCommand}) || move.ImagePullPolicy != corev1.PullIfNotPresent {
			t.Fatalf("image %q command %v pull %q", move.Image, move.Command, move.ImagePullPolicy)
		}
		if move.SecurityContext == nil || *move.SecurityContext.RunAsUser != agentID || !slices.Contains(move.SecurityContext.Capabilities.Add, "CHOWN") {
			t.Fatalf("security = %+v", move.SecurityContext)
		}
		if len(move.VolumeMounts) != 1 || move.VolumeMounts[0].MountPath != "/srv" {
			t.Fatalf("mounts = %+v", move.VolumeMounts)
		}
		// The copy is its own: changing the agent leaves the init container alone.
		podContainerNamed(pod, "agent").SecurityContext.Capabilities.Add[0] = "X"
		if move.SecurityContext.Capabilities.Add[0] != "CHOWN" {
			t.Fatal("init container shares the agent's security context")
		}
	})
	t.Run("no former uid, no chown or no agent: nothing added", func(t *testing.T) {
		for _, pod := range []*corev1.PodSpec{
			ownerMoveInitPod("--data-root=/srv", "--chown-uid=2000"),
			ownerMoveInitPod("--data-root=/srv"),
			{InitContainers: []corev1.Container{{Name: securityConfigInitContainerName}}},
		} {
			applyAgentOwnerMoveInit(pod, nil, true)
			if !slices.Equal(initNames(pod), []string{securityConfigInitContainerName}) {
				t.Fatalf("init containers = %v", initNames(pod))
			}
		}
	})
	t.Run("a running workload keeps what it started with", func(t *testing.T) {
		// Started before the init container existed: none is added.
		pod := ownerMoveInitPod(moving...)
		applyAgentOwnerMoveInit(pod, ownerMoveInitPod(moving...), false)
		if !slices.Equal(initNames(pod), []string{securityConfigInitContainerName}) {
			t.Fatalf("no prior move: init containers = %v", initNames(pod))
		}
		// Started with one: the exact prior container stays first.
		prior := ownerMoveInitPod(moving...)
		applyAgentOwnerMoveInit(prior, nil, true)
		prior.InitContainers[0].Args = append(prior.InitContainers[0].Args, "--log-level=debug")
		pod = ownerMoveInitPod(moving...)
		applyAgentOwnerMoveInit(pod, prior, false)
		if !slices.Equal(initNames(pod), []string{agentOwnerMoveInitName, securityConfigInitContainerName}) {
			t.Fatalf("init containers = %v", initNames(pod))
		}
		if !slices.Equal(pod.InitContainers[0].Args, prior.InitContainers[0].Args) {
			t.Fatalf("args = %v, want the prior %v", pod.InitContainers[0].Args, prior.InitContainers[0].Args)
		}
		// A mount the agent no longer has (a dropped mod volume) goes too.
		prior.InitContainers[0].VolumeMounts = append(prior.InitContainers[0].VolumeMounts, corev1.VolumeMount{Name: "mods-old", MountPath: "/srv/mods"})
		pod = ownerMoveInitPod(moving...)
		applyAgentOwnerMoveInit(pod, prior, false)
		if mounts := pod.InitContainers[0].VolumeMounts; len(mounts) != 1 || mounts[0].Name != "data" {
			t.Fatalf("mounts = %+v, want the agent's", mounts)
		}
		// A changed mount path while stopped: the data root follows the agent's.
		moved := slices.Clone(moving)
		moved[1] = "--data-root=/new"
		pod = ownerMoveInitPod(moved...)
		applyAgentOwnerMoveInit(pod, prior, false)
		if !slices.Contains(pod.InitContainers[0].Args, "--data-root=/new") || slices.Contains(pod.InitContainers[0].Args, "--data-root=/srv") {
			t.Fatalf("args = %v, want --data-root=/new", pod.InitContainers[0].Args)
		}
	})
	t.Run("applying twice keeps one move container", func(t *testing.T) {
		pod := ownerMoveInitPod(moving...)
		applyAgentOwnerMoveInit(pod, nil, true)
		applyAgentOwnerMoveInit(pod, nil, true)
		if !slices.Equal(initNames(pod), []string{agentOwnerMoveInitName, securityConfigInitContainerName}) {
			t.Fatalf("init containers = %v", initNames(pod))
		}
	})
}
