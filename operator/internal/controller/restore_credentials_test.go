package controller

import (
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestReviewedSnapshotReferencesStayBoundUntilCopied(t *testing.T) {
	for _, state := range []string{"secret", "config", "replaced-secret", "replaced-config", "service-at-plan", "service-at-copy", "tunnel", "reassigned", "shared-copy", "grant-on-copy"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			orig, target := provServerObj("origin"), provServerObj("target")
			target.Name = "fresh"
			target.Annotations = map[string]string{accessSnapshotUID: "snapshot", accessBackupUID: "backup"}
			name := "app-input"
			meta := metav1.ObjectMeta{Name: name, Namespace: orig.Namespace, UID: "source-input",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(orig, gp.GroupVersion.WithKind("GameServer"))}}
			var input client.Object
			switch state {
			case "config", "replaced-config":
				input = &corev1.ConfigMap{ObjectMeta: meta, Data: map[string]string{"data": "a"}}
				orig.Spec.Env = []corev1.EnvVar{{Name: "SETTING", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: "data",
				}}}}
			default:
				if state == "service-at-plan" {
					meta.Labels = map[string]string{"gameplane.local/notification-sink": "true"}
				}
				input = &corev1.Secret{ObjectMeta: meta, Data: map[string][]byte{"password": []byte("a")}}
				if state == "tunnel" {
					orig.Spec.Networking.Tunnel = &gp.GameServerTunnel{Provider: "frp", CredentialsSecretRef: &gp.SecretNameRef{Name: name}}
				} else {
					orig.Spec.Env = []corev1.EnvVar{serverCredentialInput(name)}
				}
			}
			scheme := scrapeScheme(t)
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(input).Build()
			r := RestoreReconciler{Client: cl, APIReader: cl, Scheme: scheme}
			orig.Spec.DeepCopyInto(&target.Spec)
			target.UID = ""
			plan, err := r.planOwnedRefCopies(ctx, orig, target)
			if state == "service-at-plan" {
				if !errors.Is(err, errRefNotOwned) {
					t.Fatalf("planned a service credential: %v", err)
				}
				return
			}
			if err != nil || len(plan) != 1 || plan[0].OrigUID != "source-input" {
				t.Fatalf("unbound copy: %+v %v", plan, err)
			}
			rewriteRefs(&target.Spec, plan)
			target.UID = "target"
			dst := client.ObjectKey{Name: plan[0].CopyName, Namespace: target.Namespace}
			if err := cl.Get(ctx, client.ObjectKeyFromObject(input), input); err != nil {
				t.Fatal(err)
			}
			switch state {
			case "replaced-secret", "replaced-config":
				if err := cl.Delete(ctx, input); err != nil {
					t.Fatal(err)
				}
				input.SetUID("recreated-input")
				input.SetResourceVersion("")
				if err := cl.Create(ctx, input); err != nil {
					t.Fatal(err)
				}
			case "service-at-copy":
				input.SetLabels(map[string]string{"gameplane.local/auth-provider": "true"})
				if err := cl.Update(ctx, input); err != nil {
					t.Fatal(err)
				}
			case "reassigned":
				orig.Spec.Env = nil
				orig.Spec.Networking.Tunnel = &gp.GameServerTunnel{Provider: "frp", CredentialsSecretRef: &gp.SecretNameRef{Name: name}}
			}
			err = r.ensureOwnedRefCopies(ctx, orig, target, plan)
			copyObject := input.DeepCopyObject().(client.Object)
			if state == "replaced-secret" || state == "replaced-config" || state == "service-at-copy" || state == "reassigned" {
				if !errors.Is(err, errRefNotOwned) {
					t.Fatalf("changed input: %v", err)
				}
				if err := cl.Get(ctx, dst, copyObject); !apierrors.IsNotFound(err) {
					t.Fatalf("unexpected copy: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := cl.Get(ctx, dst, copyObject); err != nil || !metav1.IsControlledBy(copyObject, target) {
				t.Fatalf("missing target input: %v", err)
			}
			// Give the fake client the UID a Kubernetes creation would assign.
			copyObject.SetUID("new-input")
			if state == "shared-copy" {
				copyObject.SetOwnerReferences(append(copyObject.GetOwnerReferences(), meta.OwnerReferences...))
			}
			if state == "grant-on-copy" {
				copyObject.SetAnnotations(map[string]string{"gameplane.local/rcon-server-other": "password"})
			}
			if err := cl.Update(ctx, copyObject); err != nil {
				t.Fatal(err)
			}
			if err := cl.Delete(ctx, input); err != nil {
				t.Fatal(err)
			}
			if state == "shared-copy" || state == "grant-on-copy" {
				if err := r.ensureOwnedRefCopies(ctx, orig, target, plan); !errors.Is(err, errRefNotOwned) {
					t.Fatalf("accepted compromised copy: %v", err)
				}
				if err := r.validateRestoredRefs(ctx, target, false); !errors.Is(err, errRefNotOwned) {
					t.Fatalf("accepted copy after source deletion: %v", err)
				}
				return
			}
			if err := r.ensureOwnedRefCopies(ctx, orig, target, plan); err != nil {
				t.Fatalf("retry required deleted source: %v", err)
			}
			if err := r.validateRestoredRefs(ctx, target, false); err != nil {
				t.Fatal(err)
			}
		})
	}
}
