package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestModpackWritesRequireTheReviewedVersion(t *testing.T) {
	ctx := t.Context()
	r, gs, _ := revisionFixture(t)
	gs.Annotations[gp.ModpackAdoptedAnnotation] = "true"
	gs.Annotations[gp.ModpackRemoveAnnotation] = "request"
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	before := gs.DeepCopy()
	applied := &gp.GameServerModpackStatus{Phase: gp.ModpackPhaseApplied}
	if err := r.patchModpackStatus(ctx, gs, applied); err != nil || before.ResourceVersion == gs.ResourceVersion {
		t.Fatalf("did not advance review version: %v", err)
	}
	if err := r.patchModpackStatus(ctx, before, &gp.GameServerModpackStatus{Phase: gp.ModpackPhaseApplying}); !apierrors.IsConflict(err) || before.Status.Modpack != nil {
		t.Fatalf("stale status write: %v, %v", err, before.Status.Modpack)
	}
	pending := gs.DeepCopy()
	if err := r.reconcileModpackAnnotations(ctx, gs); err != nil || gs.ResourceVersion == pending.ResourceVersion || gs.Annotations[gp.ModpackRemoveAnnotation] != "" || gs.Annotations[gp.ModpackAdoptedAnnotation] != "" {
		t.Fatalf("same-pass cleanup failed: %v, %v", err, gs.Annotations)
	}
	gs.Annotations[gp.ModpackRemoveAnnotation] = "new"
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	if err := r.reconcileModpackAnnotations(ctx, pending); !apierrors.IsConflict(err) || pending.Annotations[gp.ModpackRemoveAnnotation] != "request" {
		t.Fatalf("stale request cleanup: %v, %v", err, pending.Annotations)
	}
	var live gp.GameServer
	if err := r.Get(ctx, client.ObjectKeyFromObject(gs), &live); err != nil || live.Annotations[gp.ModpackRemoveAnnotation] != "new" || live.Status.Modpack == nil || live.Status.Modpack.Phase != gp.ModpackPhaseApplied {
		t.Fatalf("concurrent request or status lost: %v, %v, %v", err, live.Annotations, live.Status.Modpack)
	}
}

func TestModpackQuietAndRolledOutRequireCurrentServerController(t *testing.T) {
	for _, state := range []string{"current", "previous", "shared", "passive"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			r, gs, _ := revisionFixture(t)
			ss := wipeStoppedSet(gs)
			ss.Status.UpdateRevision = "new"
			switch state {
			case "previous":
				ss.OwnerReferences[0].UID = "previous"
			case "shared":
				ss.OwnerReferences = append(ss.OwnerReferences, metav1.OwnerReference{UID: "other"})
			case "passive":
				ss.OwnerReferences[0].Controller = nil
			}
			if err := r.Create(ctx, ss); err != nil {
				t.Fatal(err)
			}
			ok := state == "current"
			if quiet, err := r.modpackServerQuiet(ctx, gs, true); err != nil || quiet != ok {
				t.Fatalf("stopped gate: %v, %v", quiet, err)
			}
			if err := r.patchModpackStatus(ctx, gs, &gp.GameServerModpackStatus{Phase: gp.ModpackPhaseApplying}); err != nil {
				t.Fatal(err)
			}
			if err := r.reconcileModpackRollout(ctx, gs); err != nil || (gs.Status.Modpack.Phase == gp.ModpackPhaseApplied) != ok {
				t.Fatalf("rollout phase: %v, %v", gs.Status.Modpack.Phase, err)
			}
			*ss.Spec.Replicas = 1
			if err := r.Update(ctx, ss); err != nil {
				t.Fatal(err)
			}
			stale := metav1.NewTime(time.Now().Add(-time.Hour))
			gs.Status.Agent = &gp.AgentStatus{LastHeartbeat: &stale, PlayersOnline: idlePtr(int32(0))}
			if quiet, err := r.modpackServerQuiet(ctx, gs, false); err != nil || quiet {
				t.Fatalf("stale heartbeat: %v, %v", quiet, err)
			}
			now := metav1.Now()
			gs.Status.Agent.LastHeartbeat = &now
			if quiet, err := r.modpackServerQuiet(ctx, gs, false); err != nil || quiet != ok {
				t.Fatalf("live heartbeat: %v, %v", quiet, err)
			}
		})
	}
}

func TestFixedModpackAndCustomLoaderEnvRequireApprovedInputs(t *testing.T) {
	ctx := t.Context()
	r, gs, tmpl := revisionFixture(t)
	reserved := serverCredentialInput(gs.Name + "-config")
	pack := &gp.ModpackSpec{Env: []corev1.EnvVar{reserved}}
	tmpl.Spec.Capabilities = &gp.CapabilitiesSpec{Mods: &gp.ModsSpec{Registry: &gp.ModRegistrySpec{
		Providers: []gp.ModProvider{{Provider: "curseforge", Modpacks: pack}},
	}}}
	gs.Status.Modpack = &gp.GameServerModpackStatus{Applied: &gp.ModpackRef{Provider: "curseforge"}, Phase: gp.ModpackPhaseBackingUp}
	if err := r.workloadCredentials(ctx, gs, tmpl, nil); !errors.Is(err, errCredentialPurpose) {
		t.Fatalf("fixed modpack secret: %v", err)
	}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: "settings"}}
	pack.Env[0].ValueFrom = &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: cm.Name}, Key: "config"}}
	if err := r.Create(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if err := r.validateTemplateEnvSources(ctx, gs, tmpl, nil); err == nil {
		t.Fatal("mounted unowned modpack config")
	}
	cm.OwnerReferences = serverTestOwner(gs)
	if err := r.Update(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if err := r.validateTemplateEnvSources(ctx, gs, tmpl, nil); err != nil {
		t.Fatalf("owned config: %v", err)
	}
	tmpl.Spec.CustomVersion = mcCustomRule()
	tmpl.Spec.CustomVersion.Loaders[1].Env = []corev1.EnvVar{reserved}
	ver, err := resolveVersion(customServer("1.7.10", "forge"), tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.workloadCredentials(ctx, gs, tmpl, ver); !errors.Is(err, errCredentialPurpose) {
		t.Fatalf("custom loader secret: %v", err)
	}
}

type registrySourceReader struct {
	client.Reader
	secret *corev1.Secret
}

func (s registrySourceReader) Get(_ context.Context, key client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	if key.Name != curseforgeManagedName || key.Namespace != "control" {
		return errors.New("unexpected managed Secret lookup")
	}
	s.secret.DeepCopyInto(obj.(*corev1.Secret))
	return nil
}

func TestCurseForgeProjectionRequiresDedicatedManagedSource(t *testing.T) {
	t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", "site-host-key")
	for _, state := range []string{"opaque", "default", "uid", "rv", "name", "namespace", "deleting", "owner", "type", "label", "share", "dns", "rcon", "ca", "host"} {
		t.Run(state, func(t *testing.T) {
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: curseforgeManagedName, Namespace: "control", UID: "secret", ResourceVersion: "5",
				Labels: map[string]string{modRegistryLabel: "true"}, Annotations: map[string]string{curseforgeShareAnnotation: "true"}},
				Type: corev1.SecretTypeOpaque, Data: map[string][]byte{curseforgeKeyDataKey: []byte("example")}}
			r := &GameServerReconciler{ControlPlaneNamespace: "control", APIReader: registrySourceReader{secret: sec}}
			switch state {
			case "default":
				sec.Type = ""
			case "uid":
				sec.UID = ""
			case "rv":
				sec.ResourceVersion = ""
			case "name":
				sec.Name = "other"
			case "namespace":
				sec.Namespace = "games"
			case "deleting":
				now := metav1.Now()
				sec.DeletionTimestamp = &now
			case "owner":
				sec.OwnerReferences = []metav1.OwnerReference{{UID: "another"}}
			case "type":
				sec.Type = corev1.SecretTypeTLS
			case "label":
				sec.Labels = nil
			case "share":
				sec.Annotations = nil
			case "dns":
				sec.Labels["gameplane.io/dns-credentials"] = "true"
			case "rcon":
				sec.Annotations["gameplane.local/rcon-server-old"] = ""
			case "ca":
				r.AgentCASecretNamespace, r.AgentCASecretName = sec.Namespace, sec.Name
			case "host":
				t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", sec.Name)
			}
			key, shared, err := r.managedCurseForgeKey(t.Context())
			allowed := state == "opaque" || state == "default"
			if err != nil || shared != allowed || (len(key) > 0) != allowed {
				t.Fatalf("managed key projection: shared=%v, error=%v", shared, err)
			}
		})
	}
}
