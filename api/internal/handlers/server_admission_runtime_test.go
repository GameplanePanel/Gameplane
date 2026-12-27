package handlers

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestRecoverySelectionsRequireVerifiedPlacementAndCaller(t *testing.T) {
	const cl, ns = scope.DefaultCluster, scope.DefaultNamespace
	rt, actor, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:write", "backups:restore", "schedules:read", "schedules:write", "destinations:read", "destinations:manage")
	prepareRepository(t, k, "approved")
	snapshot, backup := snapshotSourceObjects()
	backup.SetAnnotations(map[string]string{access.RecoveryServerUID: string(gs.GetUID())})
	if err := unstructured.SetNestedField(backup.Object, gs.GetName(), "spec", "serverRef", "name"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["backups"]).Namespace(ns).Create(t.Context(), backup, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(volumeSnapshotGVR).Namespace(ns).Create(t.Context(), snapshot, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}

	ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), actor)
	b, err := rt.RecoveryBinding(ctx, actor.ID, cl, ns, gs.GetName(), string(gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	ctx = access.WithBinding(ctx, b)
	policy := map[string]any{"schedule": "0 1 * * *", "repoRef": map[string]any{"name": "approved", "key": "repo"}}
	check := func(c context.Context, client *kube.Client, want bool) {
		t.Helper()
		for _, live := range []*unstructured.Unstructured{nil, gs} {
			target := newServerObj(ns, "copy")
			if live != nil {
				target = live.DeepCopy()
			}
			if err := unstructured.SetNestedMap(target.Object, policy, "spec", "backupPolicy"); err != nil {
				t.Fatal(err)
			}
			if got := admitInlinePolicy(c, client, cl, ns, target.GetName(), target, live); got != want {
				t.Fatalf("inline schedule, existing=%t, got %t, want %t", live != nil, got, want)
			}
			desired := snapshotSourceServer(target.GetName())
			err := validateSnapshotDataSource(c, client, cl, ns, desired, live)
			if (err == nil) != want || (desired.GetAnnotations()[snapshotUIDAnnotation] != "") != want {
				t.Fatalf("snapshot, existing=%t, want %t, got %v", live != nil, want, err)
			}
		}
	}
	check(ctx, k, true)
	check(access.WithRuntime(ctx, nil), k, false)
	check(access.WithRuntime(ctx, &access.Runtime{Registry: rt.Registry}), k, false)
	check(auth.WithUser(ctx, &auth.User{}), k, false)
	check(ctx, fakeKubeClient(gs.DeepCopy(), snapshot.DeepCopy(), backup.DeepCopy()), false)

	// The source read can take long enough for the session to be revoked.
	revoked := false
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("get", "volumesnapshots", func(ktesting.Action) (bool, runtime.Object, error) {
		if _, err := rt.Store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID); err != nil {
			t.Fatal(err)
		}
		revoked = true
		return false, nil, nil
	})
	if err := validateSnapshotDataSource(ctx, k, cl, ns, snapshotSourceServer("copy"), nil); err == nil || !revoked {
		t.Fatalf("mid-read revocation was not enforced: %v", err)
	}
	check(ctx, k, false)
}
