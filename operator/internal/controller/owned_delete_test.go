package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func TestDeleteIfControlledBy_RemovesOnlyObjectsTheServerControls(t *testing.T) {
	scheme := testScheme(t)
	gs := &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "test-server", Namespace: "default", UID: "uid-1"},
	}

	t.Run("deletes controlled Secret", func(t *testing.T) {
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: configSecretName(gs), Namespace: gs.Namespace, UID: "config-uid"},
		}
		if err := controllerutil.SetControllerReference(gs, secret, scheme); err != nil {
			t.Fatal(err)
		}

		r := &GameServerReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, secret).Build(),
			Scheme: scheme,
		}

		err := r.deleteIfControlledBy(context.Background(), gs, secret)
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}

		// Verify the Secret is deleted
		result := &corev1.Secret{}
		err = r.Get(t.Context(), client.ObjectKeyFromObject(secret), result)
		if !apierrors.IsNotFound(err) {
			t.Fatalf("expected removal of the controlled config Secret, got %v", err)
		}
	})

	t.Run("leaves unowned Secret", func(t *testing.T) {
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      configSecretName(gs),
				Namespace: "default",
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: gameplanev1alpha1.GroupVersion.String(),
						Kind:       "GameServer",
						Name:       "other-server",
						UID:        "uid-2",
						Controller: ownerBoolPtr(true),
					},
				},
			},
		}

		r := &GameServerReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, secret).Build(),
			Scheme: scheme,
		}

		err := r.deleteIfControlledBy(context.Background(), gs, secret)
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}

		// Verify the Secret still exists
		result := &corev1.Secret{}
		err = r.Get(t.Context(), client.ObjectKeyFromObject(secret), result)
		if err != nil {
			t.Error("Secret should still exist")
		}
	})

	t.Run("leaves same-named Secret controlled by a different UID", func(t *testing.T) {
		// Regression: a namesake object whose OwnerReference has
		// the right Kind+Name but a DIFFERENT UID (e.g. a stale reference
		// left over from a deleted-and-recreated GameServer, or a crafted
		// collision) must not be treated as owned.
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:      configSecretName(gs),
				Namespace: "default",
				OwnerReferences: []metav1.OwnerReference{
					{
						APIVersion: gameplanev1alpha1.GroupVersion.String(),
						Kind:       "GameServer",
						Name:       gs.Name,
						UID:        "uid-stale",
						Controller: ownerBoolPtr(true),
					},
				},
			},
		}

		r := &GameServerReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, secret).Build(),
			Scheme: scheme,
		}

		err := r.deleteIfControlledBy(context.Background(), gs, secret)
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}

		result := &corev1.Secret{}
		err = r.Get(t.Context(), client.ObjectKeyFromObject(secret), result)
		if err != nil {
			t.Error("Secret owned by a different UID should still exist")
		}
	})

	t.Run("ignores missing Secret", func(t *testing.T) {
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "missing-secret", Namespace: "default"},
		}

		r := &GameServerReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs).Build(),
			Scheme: scheme,
		}

		err := r.deleteIfControlledBy(context.Background(), gs, secret)
		if err != nil {
			t.Errorf("unexpected error for missing object: %v", err)
		}
	})

	t.Run("ignores shared and invalid controller references with the same UID", func(t *testing.T) {
		ref := *metav1.NewControllerRef(gs, gameplanev1alpha1.GroupVersion.WithKind("GameServer"))
		for _, reason := range []string{"mixed", "group", "kind", "name", "non-controller", "namespace", "unrelated-secret"} {
			t.Run(reason, func(t *testing.T) {
				refs := []metav1.OwnerReference{ref}
				ns, name := gs.Namespace, configSecretName(gs)
				switch reason {
				case "mixed":
					refs = append(refs, metav1.OwnerReference{Name: "other", UID: "another", Kind: "GameServer", APIVersion: ref.APIVersion})
				case "group":
					refs[0].APIVersion = "other.local/v1"
				case "kind":
					refs[0].Kind = "Backup"
				case "name":
					refs[0].Name = "other"
				case "non-controller":
					refs[0].Controller = nil
				case "namespace":
					ns = "foreign"
				case "unrelated-secret":
					name = "secret-1"
				}
				sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, UID: "service", OwnerReferences: refs}}
				r := &GameServerReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(sec).Build(), Scheme: scheme}
				if err := r.deleteIfControlledBy(t.Context(), gs, sec.DeepCopy()); err != nil {
					t.Fatal(err)
				}
				var kept corev1.Secret
				if err := r.Get(t.Context(), client.ObjectKeyFromObject(sec), &kept); err != nil || kept.UID != sec.UID {
					t.Fatalf("removed %s: %v", reason, err)
				}
			})
		}
	})

	t.Run("leaves BackupSchedule even if named by controller", func(t *testing.T) {
		bs := &gameplanev1alpha1.BackupSchedule{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "test-server-auto",
				Namespace: "default",
				OwnerReferences: []metav1.OwnerReference{
					{
						Kind:       "GameServer",
						Name:       "test-server",
						UID:        "uid-1",
						Controller: ownerBoolPtr(true),
					},
				},
			},
		}

		r := &GameServerReconciler{
			Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, bs).Build(),
			Scheme: scheme,
		}

		// The lookup must use the requested kind as well as the object key.
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: "test-server-auto", Namespace: "default"},
		}
		err := r.deleteIfControlledBy(context.Background(), gs, secret)
		if err != nil {
			t.Errorf("unexpected error: %v", err)
		}

		// Verify BackupSchedule still exists
		result := &gameplanev1alpha1.BackupSchedule{}
		err = r.Get(context.Background(), types.NamespacedName{Name: "test-server-auto", Namespace: "default"}, result)
		if err != nil {
			t.Error("BackupSchedule should still exist")
		}
	})
}

// TestDeleteIfControlledBy_DeleteIsUIDPreconditioned is a regression test:
// the Delete call must carry a UID precondition matching the object read
// during the ownership check, so a replacement object created at the same
// name between that read and the Delete reaching the API server is refused
// (a real API server rejects a UID-precondition mismatch) instead of being
// deleted just because it shares the name.
func TestDeleteIfControlledBy_DeleteIsUIDPreconditioned(t *testing.T) {
	scheme := testScheme(t)
	gs := &gameplanev1alpha1.GameServer{
		ObjectMeta: metav1.ObjectMeta{Name: "test-server", Namespace: "default", UID: "uid-1"},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: configSecretName(gs), Namespace: gs.Namespace, UID: "uid-secret-1"},
	}
	if err := controllerutil.SetControllerReference(gs, secret, scheme); err != nil {
		t.Fatal(err)
	}

	var gotUID *types.UID
	var gotVersion *string
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(gs, secret).
		WithInterceptorFuncs(interceptor.Funcs{
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				do := client.DeleteOptions{}
				do.ApplyOptions(opts)
				if do.Preconditions != nil {
					gotUID = do.Preconditions.UID
					gotVersion = do.Preconditions.ResourceVersion
				}
				return c.Delete(ctx, obj, opts...)
			},
		}).Build()

	r := &GameServerReconciler{Client: cl, Scheme: scheme}

	if err := r.deleteIfControlledBy(context.Background(), gs, secret); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotUID == nil {
		t.Fatal("Delete was called without a UID precondition")
	}
	if *gotUID != secret.UID {
		t.Errorf("Delete UID precondition = %q, want %q", *gotUID, secret.UID)
	}
	if gotVersion == nil || *gotVersion == "" || *gotVersion != secret.ResourceVersion {
		t.Fatalf("expected delete fenced at observed resourceVersion %q, got %v", secret.ResourceVersion, gotVersion)
	}
}
