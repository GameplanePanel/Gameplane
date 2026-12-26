package handlers

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

const tunnelAccessRoute = "/servers/arena:tunnel-credentials"

type tunnelAccessFixture struct {
	rt     *access.Runtime
	caller *auth.User
	k      *kube.Client
	gs     *unstructured.Unstructured
	secret *corev1.Secret
	r      *chi.Mux
}

func authenticatedTunnel(t *testing.T, linked bool) tunnelAccessFixture {
	t.Helper()
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	ns := gs.GetNamespace()
	s := ownedTunnelAuthSecret(ns, gs.GetName(), string(gs.GetUID()), map[string]string{"token": "previous", "authKey": "retained"})
	tunnel := disabledFRP()
	if linked {
		tunnel["credentialsSecretRef"] = map[string]any{"name": s.Name}
	}
	if err := unstructured.SetNestedMap(gs.Object, tunnel, "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Typed.CoreV1().Secrets(ns).Create(t.Context(), s, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountTunnelCredentials(r, rt.Registry)
	return tunnelAccessFixture{rt: rt, caller: u, k: k, gs: gs, secret: s, r: r}
}

func (f tunnelAccessFixture) revoke(t *testing.T) {
	t.Helper()
	if _, err := f.rt.Store.DB.ExecContext(t.Context(), "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", f.caller.ID); err != nil {
		t.Fatal(err)
	}
}

func (f tunnelAccessFixture) checkUntouched(t *testing.T) {
	t.Helper()
	s, err := f.k.Typed.CoreV1().Secrets(f.secret.Namespace).Get(t.Context(), f.secret.Name, metav1.GetOptions{})
	if err != nil || string(s.Data["token"]) != "previous" || string(s.Data["authKey"]) != "retained" || len(s.StringData) != 0 {
		t.Fatalf("unexpected credential change: %v", err)
	}
}

func TestTunnelRechecksSessionAfterSecretLookup(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			f := authenticatedTunnel(t, true)
			read := false
			f.k.Typed.(*kubefake.Clientset).PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
				if !read {
					read = true
					f.revoke(t)
				}
				return false, nil, nil
			})
			body := putReq{Provider: "frp", Values: map[string]string{"token": "new"}}
			rr := doWithUser(t, f.r, method, tunnelAccessRoute, body, f.caller)
			if !read || rr.Code != http.StatusForbidden || strings.Contains(rr.Body.String(), "configured") {
				t.Fatalf("lookup %t, status %d %s", read, rr.Code, rr.Body)
			}
			f.checkUntouched(t)
			gs, err := f.k.GetServer(t.Context(), f.gs.GetNamespace(), f.gs.GetName())
			if err != nil || !sameModInputs(f.gs, gs) {
				t.Fatal("revoked credential changed the server", err)
			}
		})
	}
}

func TestTunnelDeleteRechecksAfterUnlink(t *testing.T) {
	for _, change := range []string{"revoked", "relinked"} {
		t.Run(change, func(t *testing.T) {
			f := authenticatedTunnel(t, true)
			unlinked := false
			f.k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("patch", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
				unlinked = true
				if change == "relinked" {
					// The patch succeeded, but another write restored the link before the next read.
					updated := f.gs.DeepCopy()
					unstructured.RemoveNestedField(updated.Object, "spec", "networking", "tunnel", "credentialsSecretRef")
					return true, updated, nil
				}
				f.revoke(t)
				return false, nil, nil
			})
			rr := doWithUser(t, f.r, http.MethodDelete, tunnelAccessRoute, nil, f.caller)
			if !unlinked || rr.Code != http.StatusForbidden {
				t.Fatalf("unlink attempted %t, got %d %s", unlinked, rr.Code, rr.Body)
			}
			f.checkUntouched(t)
		})
	}
}

func TestTunnelWriteRequiresPinnedSecretAtLink(t *testing.T) {
	for _, change := range []string{"missing-uid", "missing-version", "wrong-namespace", "wrong-name", "replaced", "rotated", "other-owner", "revoked"} {
		t.Run(change, func(t *testing.T) {
			f := authenticatedTunnel(t, false)
			reads := 0
			f.k.Typed.(*kubefake.Clientset).PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
				reads++
				s := f.secret.DeepCopy()
				switch change {
				case "missing-uid":
					s.UID = ""
				case "missing-version":
					s.ResourceVersion = ""
				case "wrong-namespace":
					s.Namespace = "other"
				case "wrong-name":
					s.Name = "other"
				default:
					if reads == 1 {
						return false, nil, nil
					}
					switch change {
					case "replaced":
						s.UID = "other"
					case "rotated":
						s.ResourceVersion = "5"
					case "other-owner":
						s.OwnerReferences[0].UID = "other"
					case "revoked":
						f.revoke(t)
						return false, nil, nil
					}
				}
				return true, s, nil
			})
			body := putReq{Provider: "frp", Values: map[string]string{"token": "new"}}
			rr := doWithUser(t, f.r, http.MethodPut, tunnelAccessRoute, body, f.caller)
			want, lookups := http.StatusConflict, 1
			if change == "revoked" {
				want = http.StatusForbidden
			}
			if change == "replaced" || change == "rotated" || change == "other-owner" || change == "revoked" {
				lookups = 2
			}
			if rr.Code != want || reads != lookups {
				t.Fatalf("status %d, reads %d: %s", rr.Code, reads, rr.Body)
			}
			for _, a := range f.k.Dynamic.(*dynamicfake.FakeDynamicClient).Actions() {
				if a.GetVerb() == "patch" {
					t.Fatal("stale Secret linked to server")
				}
			}
			if reads == 1 {
				for _, a := range f.k.Typed.(*kubefake.Clientset).Actions() {
					if a.GetVerb() == "patch" {
						t.Fatal("patched an unpinned Secret")
					}
				}
			}
		})
	}
}

func TestServerReferencesRequireMatchingCallerAndWorkload(t *testing.T) {
	f := authenticatedTunnel(t, true)
	ns := f.gs.GetNamespace()
	input := ownedServerInput("Secret", f.secret.Name, f.gs)
	if _, err := f.k.Dynamic.Resource(schema.GroupVersionResource{Version: "v1", Resource: "secrets"}).Namespace(ns).Create(t.Context(), input, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithUser(access.WithRuntime(t.Context(), f.rt), f.caller)
	b, err := f.rt.RecoveryBinding(ctx, f.caller.ID, scope.DefaultCluster, ns, f.gs.GetName(), string(f.gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	bound := access.WithBinding(ctx, b)
	valid := func(c context.Context, k *kube.Client) bool {
		return validateServerReferences(c, k, scope.DefaultCluster, ns, f.gs.DeepCopy(), f.gs) == nil
	}
	if !valid(bound, f.k) {
		t.Fatal("refused the existing owned credential")
	}
	for name, bad := range map[string]context.Context{
		"no-runtime":     access.WithRuntime(bound, nil),
		"no-binding":     ctx,
		"different-user": auth.WithUser(bound, &auth.User{ID: f.caller.ID + 1}),
	} {
		if valid(bad, f.k) {
			t.Fatalf("reference accepted %s", name)
		}
	}
	other := fakeKubeClient(input.DeepCopy())
	if valid(bound, other) {
		t.Fatal("accepted an input on a different client")
	}
	f.revoke(t)
	if valid(bound, f.k) {
		t.Fatal("accepted a revoked session")
	}
}

func TestTunnelChecksPinnedCredentialPurposeWithoutCatalogUID(t *testing.T) {
	for _, reserved := range []bool{false, true} {
		gs := newGameServer(scope.DefaultNamespace, "test-server")
		k := fakeKubeClient(gs)
		tmpl := redactTemplate()
		if reserved {
			if err := unstructured.SetNestedField(tmpl.Object, "test-server-tunnel-auth", "spec", "rcon", "passwordSecretRef", "name"); err != nil {
				t.Fatal(err)
			}
		}
		pinRedactionTemplate(t, k, gs, tmpl)
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		body := putReq{Provider: "frp", Values: map[string]string{"token": "replacement"}}
		status, raw := doTunnelReq(t, newTunnelCredsRouter(t, k), http.MethodPut, "/servers/test-server:tunnel-credentials", body)
		want := http.StatusNoContent
		if reserved {
			want = http.StatusForbidden
		}
		if status != want {
			t.Fatalf("pinned purpose reserved=%t, got %d %s", reserved, status, raw)
		}
	}
}
