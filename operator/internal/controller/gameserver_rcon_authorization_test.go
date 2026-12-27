package controller

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
)

func TestExternalRCONNeedsSecretGrant(t *testing.T) {
	for _, tc := range []struct {
		name, uid, key string
		foreignOwner   bool
	}{
		{name: "ownerless destination"},
		{name: "different server", foreignOwner: true},
		{name: "matching grant on another server's credential", uid: "server-uid", key: "password", foreignOwner: true},
		{name: "previous server identity", uid: "old-uid", key: "password"},
		{name: "different key", uid: "server-uid", key: "account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, gs, tmpl := revisionFixture(t)
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "credential", Namespace: gs.Namespace}}
			if tc.uid != "" {
				sec.Annotations = map[string]string{"gameplane.local/rcon-server-" + tc.uid: tc.key}
			}
			if tc.foreignOwner {
				sec.OwnerReferences = []metav1.OwnerReference{{Kind: "GameServer", Name: "other", UID: "other-uid"}}
			}
			if err := r.Create(t.Context(), sec); err != nil {
				t.Fatal(err)
			}
			tmpl.Spec.RCON = &gameplanev1alpha1.RCONSpec{Protocol: "source", PasswordEnv: "GAME_PASSWORD",
				PasswordSecretRef: &gameplanev1alpha1.SecretKeySelector{Name: sec.Name, Key: "password"}}
			if err := r.reconcileStatefulSet(t.Context(), gs, tmpl, nil, &materializedConfig{}, 1); !errors.Is(err, errExternalRCONNotGranted) {
				t.Fatalf("expected a Secret grant refusal, got %v", err)
			}
			var sts appsv1.StatefulSet
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &sts); !apierrors.IsNotFound(err) {
				t.Fatalf("unexpected StatefulSet lookup after refusal: %v", err)
			}
		})
	}
}

func TestExternalRCONRechecksCredentialPurpose(t *testing.T) {
	for _, mode := range []string{"shared", "generated", "foreign", "other-owned", "typed", "service", "alias", "basic"} {
		t.Run(mode, func(t *testing.T) {
			r, gs, _ := revisionFixture(t)
			sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "console", Namespace: gs.Namespace, Annotations: map[string]string{"gameplane.local/rcon-server-" + string(gs.UID): "password"}}}
			ref := *metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))
			switch mode {
			case "generated", "foreign":
				sec.Name = rconSecretName(gs)
				if mode == "foreign" {
					ref.UID = "old"
				}
				sec.OwnerReferences = []metav1.OwnerReference{ref}
			case "other-owned":
				sec.OwnerReferences = []metav1.OwnerReference{ref}
			case "typed":
				sec.Type = corev1.SecretTypeServiceAccountToken
			case "basic":
				sec.Type = corev1.SecretTypeBasicAuth
			case "service":
				sec.Labels = map[string]string{"gameplane.local/auth-provider": "external"}
			case "alias":
				gs.Spec.Env = []corev1.EnvVar{serverCredentialInput(sec.Name)}
			}
			if err := r.Create(t.Context(), sec); err != nil {
				t.Fatal(err)
			}
			want := mode == "shared" || mode == "generated" || mode == "basic"
			err := r.reconcileExternalRCON(t.Context(), gs, resolvedRCON{external: true, secretName: sec.Name, secretKey: "password"})
			if (want && err != nil) || (!want && !errors.Is(err, errExternalRCONNotGranted)) {
				t.Fatalf("authorized=%t err=%v", want, err)
			}
			var current corev1.Secret
			if err := r.Get(t.Context(), client.ObjectKeyFromObject(sec), &current); err != nil || current.ResourceVersion != sec.ResourceVersion {
				t.Fatalf("reference mutated: %v", err)
			}
		})
	}
}

func TestExternalRCONGrantAppliesToPinnedModuleTemplate(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	tmpl.Spec.RCON = &gameplanev1alpha1.RCONSpec{Protocol: "source"}
	if err := r.reconcileRCONSecret(t.Context(), gs, tmpl); err != nil {
		t.Fatal(err)
	}
	generated := client.ObjectKey{Namespace: gs.Namespace, Name: rconSecretName(gs)}
	ref := &gameplanev1alpha1.SecretKeySelector{Name: "shared", Key: "console"}
	tmpl.Spec.RCON = &gameplanev1alpha1.RCONSpec{Protocol: "source", PasswordEnv: "GAME_PASSWORD", PasswordSecretRef: ref}
	content, err := json.Marshal(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	module := &gameplanev1alpha1.Module{ObjectMeta: metav1.ObjectMeta{Name: "module", UID: "module-uid"}}
	installer := &ModuleReconciler{Client: r.Client, Scheme: r.Scheme}
	installed, err := installer.applyTemplate(t.Context(), module, &modsrc.Bundle{TemplateYAML: content}, "1.0.0", "catalog", false)
	if err != nil {
		t.Fatal(err)
	}
	gs.Spec.TemplateRef.Name = installed.Name
	digest, err := r.saveTemplateSnapshot(t.Context(), gs, installed)
	if err != nil {
		t.Fatal(err)
	}
	gs.Annotations[effectiveTemplateAnnotation] = digest
	if err := r.Update(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
	pinned, err := loadTemplateSnapshot(t.Context(), r.Client, gs, digest)
	if err != nil {
		t.Fatal(err)
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: ref.Name, Namespace: gs.Namespace}}
	reconcile := func() error { return r.reconcileStatefulSet(t.Context(), gs, pinned, nil, &materializedConfig{}, 1) }
	if err := reconcile(); !apierrors.IsNotFound(err) {
		t.Fatalf("expected the missing external Secret to block the workload: %v", err)
	}
	if err := r.Create(t.Context(), sec); err != nil {
		t.Fatal(err)
	}
	if err := reconcile(); !errors.Is(err, errExternalRCONNotGranted) {
		t.Fatalf("expected pinned module to require a grant, got %v", err)
	}
	if err := r.Get(t.Context(), generated, &corev1.Secret{}); err != nil {
		t.Fatalf("previous generated credential was lost before authorization: %v", err)
	}
	sec.Annotations = map[string]string{"gameplane.local/rcon-server-" + string(gs.UID): ref.Key}
	if err := r.Update(t.Context(), sec); err != nil {
		t.Fatal(err)
	}
	if err := reconcile(); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(t.Context(), generated, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("unexpected lookup of replaced generated credential: %v", err)
	}
	var sts appsv1.StatefulSet
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &sts); err != nil {
		t.Fatal(err)
	}
	pod := sts.Spec.Template.Spec
	if !slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool {
		return v.Name == "rcon-password" && v.Secret != nil && v.Secret.SecretName == ref.Name &&
			len(v.Secret.Items) == 1 && v.Secret.Items[0].Key == ref.Key && v.Secret.Items[0].Path == "password"
	}) {
		t.Fatal("agent volume did not select the authorized key")
	}
	if !slices.ContainsFunc(pod.Containers[1].VolumeMounts, func(m corev1.VolumeMount) bool {
		return m.Name == "rcon-password" && m.MountPath == rconAuthMountPath && m.ReadOnly
	}) {
		t.Fatal("agent did not mount the authorized volume read-only")
	}
	if !slices.ContainsFunc(pod.Containers[0].Env, func(e corev1.EnvVar) bool {
		return e.Name == "GAME_PASSWORD" && e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil &&
			e.ValueFrom.SecretKeyRef.Name == ref.Name && e.ValueFrom.SecretKeyRef.Key == ref.Key
	}) {
		t.Fatal("game environment did not select the authorized key")
	}
	sec.Annotations = nil
	if err := r.Update(t.Context(), sec); err != nil {
		t.Fatal(err)
	}
	if err := reconcile(); !errors.Is(err, errExternalRCONNotGranted) {
		t.Fatalf("existing workload accepted a revoked grant: %v", err)
	}
	var after appsv1.StatefulSet
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &after); err != nil || after.ResourceVersion != sts.ResourceVersion {
		t.Fatalf("workload changed after refusal: %v", err)
	}
	if err := r.reconcileStatefulSet(t.Context(), gs, pinned, nil, &materializedConfig{hash: "unapplied"}, 0); err != nil {
		t.Fatalf("could not stop the authorized workload after revocation: %v", err)
	}
	if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &after); err != nil {
		t.Fatal(err)
	}
	if after.Spec.Replicas == nil || *after.Spec.Replicas != 0 || !reflect.DeepEqual(sts.Spec.Template, after.Spec.Template) {
		t.Fatal("revoked workload must stop with its original pod template")
	}
	if err := reconcile(); !errors.Is(err, errExternalRCONNotGranted) {
		t.Fatalf("revoked workload restarted: %v", err)
	}
}

func TestExternalRCONRefusalPreservesWakeParking(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	ctx := t.Context()
	reconcile := func(replicas int32) error {
		return r.reconcileStatefulSet(ctx, gs, tmpl, nil, &materializedConfig{}, replicas)
	}
	if err := reconcile(1); err != nil {
		t.Fatal(err)
	}
	var running appsv1.StatefulSet
	if err := r.Get(ctx, client.ObjectKeyFromObject(gs), &running); err != nil {
		t.Fatal(err)
	}
	tmpl.Spec.RCON = &gameplanev1alpha1.RCONSpec{Protocol: "source", PasswordSecretRef: &gameplanev1alpha1.SecretKeySelector{Name: "ungranted", Key: "password"}}
	gs.Annotations[wakeStartParkedAnnotation], gs.Annotations[wakeStartEpisodeAnnotation] = wakeParkDraining, "episode"
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	if err := reconcile(1); err != nil {
		t.Fatalf("could not fence the pending wake: %v", err)
	}
	var parked appsv1.StatefulSet
	key := client.ObjectKeyFromObject(gs)
	if err := r.Get(ctx, key, &parked); err != nil {
		t.Fatal(err)
	}
	want := running.Spec.Template.DeepCopy()
	want.Spec.SchedulingGates = append(want.Spec.SchedulingGates, corev1.PodSchedulingGate{Name: wakeParkSchedulingGate})
	if !reflect.DeepEqual(parked.Spec.Template, *want) {
		t.Fatal("parking must only add the scheduling gate to the existing pod template")
	}
	delete(gs.Annotations, wakeStartParkedAnnotation)
	if err := r.Update(ctx, gs); err != nil {
		t.Fatal(err)
	}
	if err := reconcile(0); err != nil {
		t.Fatal(err)
	}
	if err := r.Get(ctx, key, &parked); err != nil {
		t.Fatal(err)
	}
	if parked.Spec.Replicas == nil || *parked.Spec.Replicas != 0 || !reflect.DeepEqual(parked.Spec.Template, *want) {
		t.Fatal("stop must retain the parked pod template while the credential is unavailable")
	}
	if err := reconcile(1); !apierrors.IsNotFound(err) {
		t.Fatalf("restart with missing credential: %v", err)
	}
}
