package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestServerInputMustHaveOneLiveOwner(t *testing.T) {
	for _, state := range []string{"valid", "missing-identity", "foreign-api", "stale-uid", "shared", "deleting", "other-namespace", "repository", "labelled-destination"} {
		t.Run(state, func(t *testing.T) {
			gs := inlineServer()
			owner := *metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))
			meta := metav1.ObjectMeta{Name: "private", Namespace: gs.Namespace, OwnerReferences: []metav1.OwnerReference{owner}}
			switch state {
			case "missing-identity":
				gs.UID = ""
				meta.OwnerReferences[0].UID = ""
			case "foreign-api":
				meta.OwnerReferences[0].APIVersion = "other.test/v1"
			case "stale-uid":
				meta.OwnerReferences[0].UID = "other"
			case "shared":
				meta.OwnerReferences = append(meta.OwnerReferences, metav1.OwnerReference{APIVersion: "v1", Kind: "Secret", Name: "second", UID: "two"})
			case "deleting":
				now := metav1.Now()
				meta.DeletionTimestamp = &now
			case "other-namespace":
				meta.Namespace = "other"
			case "repository":
				meta.Name = gs.Spec.BackupPolicy.RepoRef.Name
			case "labelled-destination":
				meta.Labels = map[string]string{backupDestinationLabel: "true"}
			}
			if got := canMountServerSecret(&corev1.Secret{ObjectMeta: meta}, gs); got != (state == "valid") {
				t.Fatalf("mount permitted=%v", got)
			}
			if got := isServerOwnedConfigMap(&corev1.ConfigMap{ObjectMeta: meta}, gs); got != (state == "valid" || state == "repository" || state == "labelled-destination") {
				t.Fatalf("config map permitted=%v", got)
			}
		})
	}
}

func TestServerInputValidationBypassesStaleCache(t *testing.T) {
	gs := inlineServer()
	scheme := scrapeScheme(t)
	owner := *metav1.NewControllerRef(gs, gp.GroupVersion.WithKind("GameServer"))
	for _, kind := range []string{"secret", "configmap"} {
		t.Run(kind, func(t *testing.T) {
			meta := metav1.ObjectMeta{Name: "settings", Namespace: gs.Namespace, OwnerReferences: []metav1.OwnerReference{owner}}
			ref := corev1.LocalObjectReference{Name: meta.Name}
			value := &corev1.EnvVarSource{}
			var old client.Object
			if kind == "secret" {
				value.SecretKeyRef = &corev1.SecretKeySelector{LocalObjectReference: ref, Key: "token"}
				old = &corev1.Secret{ObjectMeta: meta}
			} else {
				value.ConfigMapKeyRef = &corev1.ConfigMapKeySelector{LocalObjectReference: ref, Key: "name"}
				old = &corev1.ConfigMap{ObjectMeta: meta}
			}
			gs.Spec.Env = []corev1.EnvVar{{Name: "SETTING", ValueFrom: value}}
			cache := fake.NewClientBuilder().WithScheme(scheme).WithObjects(old).Build()
			r := &GameServerReconciler{Client: cache}
			if err := r.validateServerEnvSources(t.Context(), gs); err != nil {
				t.Fatalf("valid owner: %v", err)
			}
			current := old.DeepCopyObject().(client.Object)
			current.SetOwnerReferences(nil)
			r.APIReader = fake.NewClientBuilder().WithScheme(scheme).WithObjects(current).Build()
			if err := r.validateServerEnvSources(t.Context(), gs); err == nil {
				t.Fatal("used stale cached ownership for a replacement input")
			}
			tmpl := &gp.GameTemplate{}
			tmpl.Spec.Env = gs.Spec.Env
			if err := r.validateTemplateEnvSources(t.Context(), gs, tmpl, nil); err == nil {
				t.Fatal("used stale template environment authority")
			}
		})
	}
}
