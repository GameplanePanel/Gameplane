//go:build envtest

package controller

import (
	"context"
	"reflect"
	"testing"
	"time"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

func imageDefaultReconciler(t *testing.T, ns string) setupReconciler {
	t.Helper()
	seedAgentCA(t, ns, "agent-ca")
	return func(mgr manager.Manager) error {
		return (&GameServerReconciler{
			Client:                 mgr.GetClient(),
			APIReader:              mgr.GetAPIReader(),
			Scheme:                 mgr.GetScheme(),
			AgentImage:             "ghcr.io/gameplanepanel/gameplane/agent:test",
			AgentCASecretName:      "agent-ca",
			AgentCASecretNamespace: ns,
			RestrictedWorkloads:    true,
			AllowImageDefaultUser:  true,
		}).SetupWithManager(mgr)
	}
}

func gameContainerOf(t *testing.T, pod corev1.PodSpec) corev1.Container {
	t.Helper()
	for _, c := range pod.Containers {
		if c.Name == gameContainerName {
			return c
		}
	}
	t.Fatal("no game container")
	return corev1.Container{}
}

// A template that sets no user starts as its image's default user, while a
// template with a full identity keeps the Restricted profile.
func TestImageDefaultUser_StartsBesideRestrictedGames(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, imageDefaultReconciler(t, ns))

	plain := secEnvTemplate(t, &gameplanev1alpha1.GameSecuritySpec{FSGroup: secInt(1000)})
	locked := secEnvTemplate(t, &gameplanev1alpha1.GameSecuritySpec{RunAsUser: secInt(1000), FSGroup: secInt(1000)})
	for name, tmpl := range map[string]string{"plain": plain.Name, "locked": locked.Name} {
		if err := k8sClient.Create(context.Background(), buildGameServer(ns, name, tmpl)); err != nil {
			t.Fatalf("create gameserver %s: %v", name, err)
		}
	}

	ss := secEnvWaitStatefulSet(t, ns, "plain")
	if got := ss.Spec.Template.Annotations[workloadSecurityLabel]; got != workloadProfileImageDefault {
		t.Errorf("profile = %q, want %q", got, workloadProfileImageDefault)
	}
	pod := ss.Spec.Template.Spec
	if sc := gameContainerOf(t, pod).SecurityContext; sc != nil && (sc.RunAsUser != nil || sc.RunAsNonRoot != nil) {
		t.Errorf("game security context = %+v, want the image's user", sc)
	}
	if pod.SecurityContext == nil || pod.SecurityContext.RunAsNonRoot != nil || pod.SecurityContext.FSGroup == nil || *pod.SecurityContext.FSGroup != 1000 {
		t.Errorf("pod security context = %+v, want only the template's fsGroup", pod.SecurityContext)
	}
	if pod.AutomountServiceAccountToken == nil || *pod.AutomountServiceAccountToken {
		t.Error("the game can read the pod's API credentials")
	}

	ss = secEnvWaitStatefulSet(t, ns, "locked")
	if got := ss.Spec.Template.Annotations[workloadSecurityLabel]; got != workloadProfileRestricted {
		t.Errorf("profile = %q, want %q", got, workloadProfileRestricted)
	}
	if sc := gameContainerOf(t, ss.Spec.Template.Spec).SecurityContext; sc == nil || sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
		t.Errorf("game security context = %+v, want Restricted", sc)
	}
}

// Saving an override that moves a running server between the two profiles must
// not change its pod template, which would restart the game.
func TestImageDefaultUser_OverrideLeavesRunningPodAlone(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, imageDefaultReconciler(t, ns))

	tmpl := secEnvTemplate(t, &gameplanev1alpha1.GameSecuritySpec{FSGroup: secInt(1000)})
	if err := k8sClient.Create(context.Background(), buildGameServer(ns, "smp", tmpl.Name)); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	ss := secEnvWaitStatefulSet(t, ns, "smp")
	secEnvSeedPod(t, ss, map[string]string{securityAppliedAnnotation: ss.Spec.Template.Annotations[securityAppliedAnnotation]}, true)
	before := ss.Spec.Template.DeepCopy()

	gs := getGameServer(t, ns, "smp")
	base := gs.DeepCopy()
	gs.Spec.Security = &gameplanev1alpha1.GameServerSecuritySpec{RunAsUser: &gameplanev1alpha1.SecurityIDOverride{Value: secInt(2000)}}
	if err := k8sClient.Patch(context.Background(), gs, client.MergeFrom(base)); err != nil {
		t.Fatalf("save override: %v", err)
	}
	eventually(t, func() (bool, string) {
		secEnvNudge(t, ns, "smp")
		st := getGameServer(t, ns, "smp").Status.Security
		return st != nil && st.Desired.RunAsUser.Value != nil && *st.Desired.RunAsUser.Value == 2000, "override not seen yet"
	})
	consistently(t, 2*time.Second, func() (bool, string) {
		cur, ok := secEnvGetStatefulSet(t, ns, "smp")
		if !ok {
			return false, "statefulset gone"
		}
		return reflect.DeepEqual(cur.Spec.Template, *before), "pod template changed while the server runs"
	})
}

// The mods-wipe step stays in the pod template after a modpack was removed. It
// must keep the running game's user when an override asks for the image's user.
func TestImageDefaultUser_OverrideKeepsInitContainerUser(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, imageDefaultReconciler(t, ns))

	tmpl := buildModpackTemplate(uniqueName("minecraft"))
	tmpl.Spec.Security = &gameplanev1alpha1.GameSecuritySpec{RunAsUser: secInt(1000), FSGroup: secInt(1000)}
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)
	gs := buildGameServer(ns, "pack", tmpl.Name)
	gs.Spec.Version = "1.21.4-forge"
	gs.Spec.Modpack = modpackSpecOf("curseforge", "all-the-mods-10", "100")
	if err := k8sClient.Create(context.Background(), gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	modpackReadyIs(t, ns, "pack", "True")
	removePack(t, ns, "pack", `{"requestId":"r1","backupFirst":false}`)
	eventually(t, func() (bool, string) {
		return wipeInitOf(t, ns, "pack") != nil, "no wipe step yet"
	})
	// Reports the rollout as finished, which the operator waits for before it
	// clears the annotation.
	modpackReadyIs(t, ns, "pack", "True")
	annotationGone(t, ns, "pack", gameplanev1alpha1.ModpackRemoveAnnotation)
	wipe := wipeInitOf(t, ns, "pack")
	if wipe == nil || wipe.SecurityContext == nil || wipe.SecurityContext.RunAsUser == nil || *wipe.SecurityContext.RunAsUser != 1000 {
		t.Fatalf("wipe step = %+v, want it to run as 1000", wipe)
	}

	mutateGameServer(t, ns, "pack", func(g *gameplanev1alpha1.GameServer) {
		g.Spec.Security = &gameplanev1alpha1.GameServerSecuritySpec{RunAsUser: &gameplanev1alpha1.SecurityIDOverride{UseImageDefault: secBool(true)}}
	})
	eventually(t, func() (bool, string) {
		secEnvNudge(t, ns, "pack")
		st := getGameServer(t, ns, "pack").Status.Security
		return st != nil && st.Desired.RunAsUser.Value == nil, "override not seen yet"
	})
	consistently(t, 2*time.Second, func() (bool, string) {
		cur := wipeInitOf(t, ns, "pack")
		return cur != nil && reflect.DeepEqual(cur.SecurityContext, wipe.SecurityContext), "the wipe step's security context changed while the server runs"
	})
}
