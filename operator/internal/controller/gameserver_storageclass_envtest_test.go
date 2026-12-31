//go:build envtest

package controller

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// waitPVCClass waits until the PVC whose name starts with prefix exists and
// checks its class.
func waitPVCClass(t *testing.T, ns, prefix, want string) {
	t.Helper()
	var got string
	eventually(t, func() (bool, string) {
		var list corev1.PersistentVolumeClaimList
		if err := k8sClient.List(context.Background(), &list, client.InNamespace(ns)); err != nil {
			return false, "list pvcs: " + err.Error()
		}
		for i := range list.Items {
			if strings.HasPrefix(list.Items[i].Name, prefix) {
				got = ptr.Deref(list.Items[i].Spec.StorageClassName, "")
				return true, ""
			}
		}
		return false, "no pvc named " + prefix + "*"
	})
	if got != want {
		t.Fatalf("pvc %s* class = %q, want %q", prefix, got, want)
	}
}

// TestGameServerStorage_LaterVolumesFollowData: a server runs on one storage,
// then the template's default changes. The extra and mod volumes made after
// that land next to the data, not on the new default, and status names the
// storage the data is really on.
func TestGameServerStorage_LaterVolumesFollowData(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconcilerStorageClass(t, ns, "install-default"))

	tmpl := buildVersionedTemplate(uniqueName("minecraft"))
	tmpl.Spec.Storage.StorageClassName = ptr.To("first-class")
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)
	gs := buildGameServer(ns, "smp", tmpl.Name)
	gs.Spec.Version = "1.21.4-paper"
	if err := k8sClient.Create(context.Background(), gs); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	waitPVCClass(t, ns, "smp-data", "first-class")
	eventually(t, func() (bool, string) {
		got := getGameServer(t, ns, "smp").Status.StorageClassName
		return got == "first-class", "status.storageClassName = " + got
	})

	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var live gameplanev1alpha1.GameTemplate
		if err := k8sClient.Get(context.Background(), types.NamespacedName{Name: tmpl.Name}, &live); err != nil {
			return err
		}
		live.Spec.Storage.StorageClassName = ptr.To("second-class")
		return k8sClient.Update(context.Background(), &live)
	}); err != nil {
		t.Fatalf("change the template's class: %v", err)
	}
	var before corev1.PersistentVolumeClaimList
	if err := k8sClient.List(context.Background(), &before, client.InNamespace(ns)); err != nil {
		t.Fatalf("list pvcs: %v", err)
	}
	known := map[string]bool{}
	for i := range before.Items {
		known[before.Items[i].Name] = true
	}
	if err := retryUpdateGameServer(t, ns, "smp", func(gs *gameplanev1alpha1.GameServer) {
		gs.Spec.Version = "1.21.4-forge"
		gs.Spec.Storage = &gameplanev1alpha1.GameStorageSpec{Extra: []gameplanev1alpha1.ExtraVolumeSpec{
			{Name: "worlds", MountPath: "/worlds", Size: resource.MustParse("1Gi")},
		}}
	}); err != nil {
		t.Fatalf("add volumes: %v", err)
	}

	waitPVCClass(t, ns, "smp-extra-worlds", "first-class")
	eventually(t, func() (bool, string) {
		var after corev1.PersistentVolumeClaimList
		if err := k8sClient.List(context.Background(), &after, client.InNamespace(ns)); err != nil {
			return false, "list pvcs: " + err.Error()
		}
		mods := 0
		for i := range after.Items {
			pvc := &after.Items[i]
			if known[pvc.Name] || pvc.Name == "smp-extra-worlds" {
				continue
			}
			mods++
			if class := ptr.Deref(pvc.Spec.StorageClassName, ""); class != "first-class" {
				t.Fatalf("mod volume %s class = %q, want first-class", pvc.Name, class)
			}
		}
		return mods > 0, "the forge mod volume does not exist yet"
	})
	if got := getGameServer(t, ns, "smp").Status.StorageClassName; got != "first-class" {
		t.Errorf("status.storageClassName = %q after the template changed, want first-class", got)
	}
}

// TestGameServerStorage_StatusFollowsVolumeNotSpec: editing the class of an
// existing server moves nothing, so status keeps naming the volume's class, and
// a volume added from then on still lands next to the data.
func TestGameServerStorage_StatusFollowsVolumeNotSpec(t *testing.T) {
	ns := newNamespace(t)
	startMgr(t, ns, withGameServerReconcilerStorageClass(t, ns, "install-default"))

	tmpl := buildGameTemplate(uniqueName("valheim"))
	if err := k8sClient.Create(context.Background(), tmpl); err != nil {
		t.Fatalf("create template: %v", err)
	}
	deleteCleanup(t, tmpl)
	if err := k8sClient.Create(context.Background(), buildGameServer(ns, "smp", tmpl.Name)); err != nil {
		t.Fatalf("create gameserver: %v", err)
	}
	eventually(t, func() (bool, string) {
		got := getGameServer(t, ns, "smp").Status.StorageClassName
		return got == "install-default", "status.storageClassName = " + got
	})

	if err := retryUpdateGameServer(t, ns, "smp", func(gs *gameplanev1alpha1.GameServer) {
		gs.Spec.Storage = &gameplanev1alpha1.GameStorageSpec{
			StorageClassName: ptr.To("other"),
			Extra:            []gameplanev1alpha1.ExtraVolumeSpec{{Name: "worlds", MountPath: "/worlds", Size: resource.MustParse("1Gi")}},
		}
	}); err != nil {
		t.Fatalf("change the class: %v", err)
	}
	waitPVCClass(t, ns, "smp-extra-worlds", "install-default")
	consistently(t, defaultEventuallyInterval*5, func() (bool, string) {
		got := getGameServer(t, ns, "smp").Status.StorageClassName
		return got == "install-default", "status.storageClassName = " + got
	})
}

// TestVolumeSnapshotRestore_KeepsStorage: the restored server is placed on the
// storage its snapshot comes from. Without the source volume the copied spec
// stays as it is.
func TestVolumeSnapshotRestore_KeepsStorage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		withVolume bool
		want       string
	}{
		{"source volume exists", true, "source-class"},
		{"source volume is gone", false, "spec-class"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ns := newNamespace(t)
			startMgr(t, ns, withRestoreReconciler())

			orig := buildGameServer(ns, "smp", "seed-template")
			orig.Spec.Storage = &gameplanev1alpha1.GameStorageSpec{StorageClassName: ptr.To("spec-class")}
			if err := k8sClient.Create(context.Background(), orig); err != nil {
				t.Fatalf("create original gameserver: %v", err)
			}
			deleteCleanup(t, orig)
			if tc.withVolume {
				pvc := &corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{Name: "smp-data", Namespace: ns},
					Spec: corev1.PersistentVolumeClaimSpec{
						StorageClassName: ptr.To("source-class"),
						AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
						},
					},
				}
				if err := controllerutil.SetControllerReference(orig, pvc, scheme); err != nil {
					t.Fatalf("set controller ref: %v", err)
				}
				if err := k8sClient.Create(context.Background(), pvc); err != nil {
					t.Fatalf("create source volume: %v", err)
				}
				deleteCleanup(t, pvc)
			}
			if err := k8sClient.Create(context.Background(), buildVolumeSnapshotBackup(ns, "smp-vs", "smp")); err != nil {
				t.Fatalf("create backup: %v", err)
			}
			deleteCleanup(t, &gameplanev1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "smp-vs", Namespace: ns}})
			markBackupSucceededVolumeSnapshot(t, ns, "smp-vs", "snap-1", "snapcontent-smp-vs")
			if err := k8sClient.Create(context.Background(), buildRestore(ns, "rs-1", "smp-vs", "smp-restored")); err != nil {
				t.Fatalf("create restore: %v", err)
			}
			deleteCleanup(t, &gameplanev1alpha1.Restore{ObjectMeta: metav1.ObjectMeta{Name: "rs-1", Namespace: ns}})

			var got string
			eventually(t, func() (bool, string) {
				var restored gameplanev1alpha1.GameServer
				if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: "smp-restored"}, &restored); err != nil {
					return false, "restored gameserver not yet created: " + err.Error()
				}
				if restored.Spec.Storage == nil {
					return false, "restored gameserver has no storage"
				}
				got = ptr.Deref(restored.Spec.Storage.StorageClassName, "")
				return true, ""
			})
			if got != tc.want {
				t.Fatalf("restored class = %q, want %q", got, tc.want)
			}
		})
	}
}
