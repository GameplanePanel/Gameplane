package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func agentIDs(c corev1.Container) (uid, gid int64) {
	if c.SecurityContext == nil || c.SecurityContext.RunAsUser == nil || c.SecurityContext.RunAsGroup == nil {
		return -1, -1
	}
	return *c.SecurityContext.RunAsUser, *c.SecurityContext.RunAsGroup
}

// TestWithAgentIdentity covers which uid and gid the agent runs as: the game's
// uid with its group, else the fsGroup, else the image group; no known
// non-root game uid keeps the agent's own identity.
func TestWithAgentIdentity(t *testing.T) {
	for _, tc := range []struct {
		name             string
		uid, gid, fs     *int64
		wantUID, wantGID int64
	}{
		{"game uid and gid", ptrTo(int64(1000)), ptrTo(int64(1001)), ptrTo(int64(1002)), 1000, 1001},
		{"fsGroup when no gid", ptrTo(int64(1000)), nil, ptrTo(int64(1002)), 1000, 1002},
		{"image group when neither", ptrTo(int64(1000)), nil, nil, 1000, 65532},
		{"root gid ignored", ptrTo(int64(1000)), ptrTo(int64(0)), nil, 1000, 65532},
	} {
		in := buildAgentContainer(filesStartTestServer(), &gameplanev1alpha1.GameTemplate{}, nil, "agent:test", "", "")
		got := withAgentIdentity(in, tc.uid, tc.gid, tc.fs)
		if u, g := agentIDs(got); u != tc.wantUID || g != tc.wantGID {
			t.Errorf("%s: agent runs as %d:%d, want %d:%d", tc.name, u, g, tc.wantUID, tc.wantGID)
		}
		if *in.SecurityContext.RunAsUser != 65532 || in.SecurityContext.RunAsGroup != nil {
			t.Errorf("%s: input container changed: %+v", tc.name, in.SecurityContext)
		}
		if got.SecurityContext.RunAsNonRoot == nil || !*got.SecurityContext.RunAsNonRoot {
			t.Errorf("%s: RunAsNonRoot dropped", tc.name)
		}
	}
	for name, uid := range map[string]*int64{"image default": nil, "root": ptrTo(int64(0))} {
		in := buildAgentContainer(filesStartTestServer(), &gameplanev1alpha1.GameTemplate{}, nil, "agent:test", "", "")
		got := withAgentIdentity(in, uid, ptrTo(int64(1000)), ptrTo(int64(1000)))
		if *got.SecurityContext.RunAsUser != 65532 || got.SecurityContext.RunAsGroup != nil {
			t.Errorf("%s: agent identity changed: %+v", name, got.SecurityContext)
		}
	}
}

// TestApplyAgentIdentity reads the ids from the pod's game container and pod
// fsGroup, as rendered after the security restore.
func TestApplyAgentIdentity(t *testing.T) {
	pod := corev1.PodSpec{
		SecurityContext: &corev1.PodSecurityContext{FSGroup: ptrTo(int64(1000))},
		Containers: []corev1.Container{
			{Name: gameContainerName, SecurityContext: &corev1.SecurityContext{RunAsUser: ptrTo(int64(1000))}},
			buildAgentContainer(filesStartTestServer(), &gameplanev1alpha1.GameTemplate{}, nil, "agent:test", "", ""),
		},
	}
	applyAgentIdentity(&pod)
	if u, g := agentIDs(pod.Containers[1]); u != 1000 || g != 1000 {
		t.Fatalf("agent runs as %d:%d, want 1000:1000", u, g)
	}
}

// TestFilesPodRunsAgentAsGameUser checks the file-only pod: the agent takes
// the server's resolved ids (override included) and the pod repairs group
// access on every start.
func TestFilesPodRunsAgentAsGameUser(t *testing.T) {
	r := &GameServerReconciler{Scheme: testScheme(t), AgentImage: "agent:test"}
	tmpl := &gameplanev1alpha1.GameTemplate{}
	tmpl.Spec.Security = &gameplanev1alpha1.GameSecuritySpec{RunAsUser: ptrTo(int64(1000)), RunAsGroup: ptrTo(int64(1000)), FSGroup: ptrTo(int64(1000))}
	gs := filesStartTestServer()
	gs.Spec.Security = &gameplanev1alpha1.GameServerSecuritySpec{FSGroup: &gameplanev1alpha1.SecurityIDOverride{Value: ptrTo(int64(3000))}}
	pod, err := r.buildFilesPod(gs, tmpl, nil)
	if err != nil {
		t.Fatal(err)
	}
	if u, g := agentIDs(pod.Spec.Containers[0]); u != 1000 || g != 1000 {
		t.Errorf("agent runs as %d:%d, want 1000:1000", u, g)
	}
	sec := pod.Spec.SecurityContext
	if sec == nil || sec.FSGroup == nil || *sec.FSGroup != 3000 {
		t.Fatalf("pod fsGroup = %+v, want the server override 3000", sec)
	}
	if sec.FSGroupChangePolicy == nil || *sec.FSGroupChangePolicy != corev1.FSGroupChangeAlways {
		t.Errorf("fsGroupChangePolicy = %v, want Always", sec.FSGroupChangePolicy)
	}
}
