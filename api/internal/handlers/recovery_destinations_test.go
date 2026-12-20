package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func prepareRepository(t *testing.T, k *kube.Client, name string) *corev1.Secret {
	t.Helper()
	secrets := k.Typed.CoreV1().Secrets(scope.DefaultNamespace)
	s, err := secrets.Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	s.Data = map[string][]byte{"repo": []byte("s3:bucket/" + name), "password": []byte("server-side")}
	updated, err := secrets.Update(t.Context(), s, metav1.UpdateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return updated
}

func TestRecoveryDestinationRequiresCompleteLiveSecret(t *testing.T) {
	ns := scope.DefaultNamespace
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:write")
	ctx := access.WithRuntime(auth.WithUser(t.Context(), user), rt)
	b, err := rt.RecoveryBinding(ctx, user.ID, "local", ns, gs.GetName(), string(gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"repoRef": map[string]any{"name": "approved"}}}}
	check := func(ctx context.Context, expected string) {
		t.Helper()
		options, approved, err := recoveryDestinations(ctx, k, b, "approved")
		if err != nil || approved != expected {
			t.Fatalf("lookup %#v %q %v", options, approved, err)
		}
		want := ""
		if expected != "" {
			want = "uid-" + expected
		}
		if name, uid := recoveryPointDestination(ctx, k, b); name != expected || uid != want {
			t.Fatalf("point %q/%q want %q/%q", name, uid, expected, want)
		}
		target := &modTarget{k: k, server: b.Server.Object, namespace: ns}
		req := httptest.NewRequestWithContext(access.WithBinding(ctx, b), http.MethodPost, "/", nil)
		if name := (&registryHandler{}).modpackViewFor(req, target, b.Server.Object, false).BackupDestination; name != expected {
			t.Fatalf("pack recipient %q, want %q", name, expected)
		}
		if _, ok := approvedRepository(ctx, k, b, job); ok != (expected == "approved") {
			t.Fatalf("policy %q granted first repo = %t", expected, ok)
		}
	}
	check(ctx, "")
	prepareRepository(t, k, "other")
	check(ctx, "other")
	secret := prepareRepository(t, k, "approved")
	check(ctx, "approved")
	for _, malformed := range []map[string]any{
		{"strategy": int64(7), "repoRef": map[string]any{"name": "approved"}},
		{"strategy": "volume-snapshot", "repoRef": "approved"},
		{"strategy": "volume-snapshot", "repoRef": nil},
	} {
		if _, ok := approvedRepository(ctx, k, b, &unstructured.Unstructured{Object: map[string]any{"spec": malformed}}); ok {
			t.Fatal("invalid strategy or repository selection")
		}
	}
	_ = unstructured.SetNestedField(b.Server.Object.Object, "other", "spec", "backupPolicy", "repoRef", "name")
	check(ctx, "other")
	for _, pin := range []string{"", "stale", "uid-other"} {
		b.Server.Object.SetAnnotations(map[string]string{access.RecoveryDestinationUID: pin})
		want := ""
		if pin == "uid-other" {
			want = "other"
		}
		check(ctx, want)
	}
	b.Server.Object.SetAnnotations(nil)
	unstructured.RemoveNestedField(b.Server.Object.Object, "spec", "backupPolicy", "repoRef")
	check(ctx, "")
	unstructured.RemoveNestedField(b.Server.Object.Object, "spec", "backupPolicy")
	b.Server.Object.SetAnnotations(map[string]string{access.RecoveryDestinationUID: ""})
	check(ctx, "")
	b.Server.Object.SetAnnotations(nil)
	secret.Data["repo"] = []byte("sftp:files.invalid:archive")
	secret.Data[destinationSSHKeyKey] = []byte("server key")
	secrets := k.Typed.CoreV1().Secrets(ns)
	if _, err := secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check(ctx, "other")
	secret.Data[destinationKnownHostsKey] = []byte("host")
	if _, err := secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	check(ctx, "approved")
}

func TestRecoveryDestinationsDoNotApproveIncompleteLists(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:write", "destinations:read", "destinations:manage")
	secret := prepareRepository(t, k, "approved")
	ctx := access.WithRuntime(auth.WithUser(t.Context(), u), rt)
	b, err := rt.RecoveryBinding(ctx, u.ID, "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	for _, condition := range []string{"continue", "remaining", "duplicate"} {
		t.Run(condition, func(t *testing.T) {
			k.Typed.(*kubefake.Clientset).PrependReactor("list", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
				list := &corev1.SecretList{Items: []corev1.Secret{*secret}}
				switch condition {
				case "continue":
					list.Continue = "next"
				case "remaining":
					count := int64(1)
					list.RemainingItemCount = &count
				case "duplicate":
					other := secret.DeepCopy()
					other.UID = "other"
					list.Items = append(list.Items, *other)
				}
				return true, list, nil
			})
			if repos, approved, err := recoveryDestinations(ctx, k, b, "approved"); err == nil || approved != "" || len(repos) != 0 {
				t.Fatalf("partial options %v %q %v", repos, approved, err)
			}
			if name, uid := recoveryPointDestination(ctx, k, b); name != "" || uid != "" {
				t.Fatal("selected recovery point on incomplete list")
			}
			req := httptest.NewRequestWithContext(access.WithBinding(ctx, b), http.MethodPost, "/", nil)
			if name := (&registryHandler{}).modpackViewFor(req, &modTarget{k: k, namespace: gs.GetNamespace(), server: b.Server.Object}, b.Server.Object, false).BackupDestination; name != "" {
				t.Fatal("selected modpack destination on incomplete list")
			}
			job := &unstructured.Unstructured{Object: map[string]any{"spec": map[string]any{"repoRef": map[string]any{"name": "approved"}}}}
			if _, ok := approvedRepository(ctx, k, b, job); ok {
				t.Fatal("approved backup on incomplete list")
			}
		})
	}
}

func TestRecoveryOptionsRecheckAuthorizationAfterList(t *testing.T) {
	for _, reason := range []string{"changed-policy", "lost-permission"} {
		t.Run(reason, func(t *testing.T) {
			rt, u, k, gs := inlineTestPlacement(t, "servers:read", "backups:read", "backups:write")
			prepareRepository(t, k, "approved")
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountServerSettings(r, rt.Registry, nil)
			changed := false
			k.Typed.(*kubefake.Clientset).PrependReactor("list", "secrets", func(clienttesting.Action) (bool, runtime.Object, error) {
				if !changed {
					changed = true
					if reason == "changed-policy" {
						_ = unstructured.SetNestedField(gs.Object, "other", "spec", "backupPolicy", "repoRef", "name")
						if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
							t.Fatal(err)
						}
					} else if err := blockContentAction(t.Context(), rt, u.ID, "backups.create"); err != nil {
						t.Fatal(err)
					}
				}
				return false, nil, nil
			})
			rec := doWithUser(t, r, "GET", "/servers/arena/access/recovery-options?expectedUid=server-uid", nil, u)
			if !changed || rec.Code != 404 {
				t.Fatalf("stale options after %s: %d %s", reason, rec.Code, rec.Body)
			}
		})
	}
}

func TestInlinePreviewAndPauseDoNotEraseInvalidApproval(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:write", "schedules:read", "schedules:write", "destinations:read", "destinations:manage")
	prepareRepository(t, k, "approved")
	ctx := access.WithRuntime(auth.WithUser(t.Context(), u), rt)
	policy := map[string]any{"schedule": "0 1 * * *", "repoRef": map[string]any{"name": "approved", "key": "repo"}}
	_ = unstructured.SetNestedMap(gs.Object, policy, "spec", "backupPolicy")
	gs.SetAnnotations(map[string]string{access.RecoveryDestinationUID: ""})
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := rt.RecoveryBinding(ctx, u.ID, "local", gs.GetNamespace(), gs.GetName(), string(gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	ctx = access.WithBinding(ctx, b)
	const remove = "schedules.delete"
	rq := access.Request{Action: remove, Operation: access.Projection(remove)}
	if d := previewInlinePolicy(ctx, b, rq, map[string]any{"otherKey": nil}, nil); d.Status == access.Permitted {
		t.Fatal("unrecognized proposal interpreted as deletion")
	}
	if d := previewInlinePolicy(ctx, b, rq, map[string]any{"backupPolicy": nil}, nil); d.Status != access.Permitted {
		t.Fatal("could not remove stale policy")
	}
	paused := gs.DeepCopy()
	_ = unstructured.SetNestedField(paused.Object, true, "spec", "backupPolicy", "suspend")
	if !admitInlinePolicy(ctx, k, "local", gs.GetNamespace(), gs.GetName(), paused, gs) {
		t.Fatal("pause must remain available")
	}
	if pin, ok := paused.GetAnnotations()[access.RecoveryDestinationUID]; !ok || pin != "" {
		t.Fatal("pause removed or replaced the invalid pin")
	}
	if admitInlinePolicy(ctx, k, "local", gs.GetNamespace(), gs.GetName(), gs.DeepCopy(), paused) {
		t.Fatal("resume inherited the empty pin")
	}
}
