package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func ownedServerInput(kind, name string, server *unstructured.Unstructured) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": kind}}
	obj.SetName(name)
	obj.SetNamespace(server.GetNamespace())
	obj.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: gameServerAPIVersion, Kind: "GameServer", Name: server.GetName(), UID: server.GetUID()}})
	return obj
}

func TestGameServerInputsRequireSoleLiveOwner(t *testing.T) {
	live := identityServer("authorized")
	for kind, key := range map[string]string{"Secret": "secretKeyRef", "ConfigMap": "configMapKeyRef"} {
		for _, tc := range []string{"current", "missing-uid", "shared", "foreign-api", "deleting", "creation"} {
			t.Run(kind+"/"+tc, func(t *testing.T) {
				input := ownedServerInput(kind, "settings", live)
				owners := input.GetOwnerReferences()
				switch tc {
				case "missing-uid", "creation":
					owners[0].UID = ""
				case "shared":
					owners = append(owners, metav1.OwnerReference{Kind: "GameServer", APIVersion: gameServerAPIVersion, Name: "other", UID: "other"})
				case "foreign-api":
					owners[0].APIVersion = "foreign.example/v1"
				case "deleting":
					now := metav1.Now()
					input.SetDeletionTimestamp(&now)
				}
				input.SetOwnerReferences(owners)
				k := fakeKubeClient(live, input)
				desired := live.DeepCopy()
				desired.Object["spec"].(map[string]any)["env"] = []any{map[string]any{"name": "OPTION", "valueFrom": map[string]any{key: map[string]any{"name": "settings", "key": "setting"}}}}
				previous := live
				if tc == "creation" {
					previous = nil
				}
				err := validateAndProtectGameServer(t.Context(), k, scope.DefaultCluster, live.GetNamespace(), live.GetName(), desired, previous)
				if (err == nil) != (tc == "current") {
					t.Fatalf("reference validation error = %v", err)
				}
				if kind == "Secret" {
					sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{OwnerReferences: owners, DeletionTimestamp: input.GetDeletionTimestamp()}}
					if got := isServerOwnedSecretObject(sec, live.GetName(), live.GetUID()); got != (tc == "current") {
						t.Fatalf("typed ownership=%v", got)
					}
				}
			})
		}
	}
}

func TestTunnelCredentialsRefuseDifferentOwnedSecret(t *testing.T) {
	gs := identityServer("authorized")
	sec := identitySecret()
	sec.Name = "unrelated-secret"
	if err := unstructured.SetNestedField(gs.Object, sec.Name, "spec", "networking", "tunnel", "credentialsSecretRef", "name"); err != nil {
		t.Fatal(err)
	}
	k := fakeKubeClient(gs)
	secrets := k.Typed.CoreV1().Secrets(gs.GetNamespace())
	if _, err := secrets.Create(t.Context(), sec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	router := newTunnelCredsRouter(k)
	path := "/servers/alpha:tunnel-credentials"
	if status, raw := doTunnelReq(t, router, http.MethodGet, path, nil); status != 200 || bytes.Contains(raw, []byte(`"configured":true`)) || bytes.Contains(raw, []byte(`"token"`)) {
		t.Fatalf("GET %d %s", status, raw)
	}
	if status, _ := doTunnelReq(t, router, http.MethodDelete, path, nil); status != 403 {
		t.Fatalf("DELETE returned %d", status)
	}
	if _, err := secrets.Get(t.Context(), sec.Name, metav1.GetOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelRotationDoesNotOverrideRemovalBlock(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	ns := gs.GetNamespace()
	ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), u)
	if _, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
 VALUES('hold-tunnel',?,'local','local-generation',?,?,?,?,'tunnelCredentials.remove','[]')`, u.ID, ns, "uid-"+ns, gs.GetName(), string(gs.GetUID())); err != nil {
		t.Fatal(err)
	}
	secret := ownedTunnelAuthSecret(ns, gs.GetName(), string(gs.GetUID()), map[string]string{"token": "previous", "secretKey": "retained"})
	secrets := k.Typed.CoreV1().Secrets(ns)
	if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := rt.RecoveryBinding(ctx, u.ID, "local", ns, gs.GetName(), string(gs.GetUID()))
	if err != nil {
		t.Fatal(err)
	}
	change := gs.DeepCopy()
	if err := unstructured.SetNestedField(change.Object, "tailscale", "spec", "networking", "tunnel", "provider"); err != nil {
		t.Fatal(err)
	}
	pruneTunnelProviderOnSpecChange(access.WithBinding(ctx, b), k, ns, gs.GetName(), gs, change)
	if got, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{}); err != nil || string(got.Data["token"]) != "previous" {
		t.Fatal("generic update removed credential", err)
	}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountTunnelCredentials(r, rt.Registry)
	path := "/servers/arena:tunnel-credentials"
	if rec := doWithUser(t, r, http.MethodPut, path, putReq{Provider: "frp", Values: map[string]string{"token": "rotated"}}, u); rec.Code != 204 {
		t.Fatalf("replace: %d %s", rec.Code, rec.Body)
	}
	if rec := doWithUser(t, r, http.MethodDelete, path, nil, u); rec.Code < 400 {
		t.Fatalf("delete: %d", rec.Code)
	}
	got, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{})
	if err != nil || string(got.Data["secretKey"]) != "retained" || got.StringData["token"] != "rotated" {
		t.Fatal("rotation lost an inactive provider credential", err)
	}
}

func TestTunnelCredentialPinsAndBodyCannotBeAmbiguous(t *testing.T) {
	const path = "/servers/alpha:tunnel-credentials"
	const body = `{"provider":"frp","values":{"token":"fresh"}}`
	gs := identityServer("authorized")
	k := fakeKubeClient(gs)
	router := newTunnelCredsRouter(k)
	for _, query := range []string{"expectedUid=", "expectedUid=authorized&expectedUid=stale", "resourceVersion=", "resourceVersion=10&resourceVersion=9", "resourceVersion=%XX"} {
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			status, _ := doTunnelReq(t, router, method, path+"?"+query, putReq{Provider: "frp", Values: map[string]string{"token": "fresh"}})
			if status < 400 {
				t.Fatalf("%s %s accepted (%d)", method, query, status)
			}
		}
	}
	for _, raw := range []string{body + body, body + string(bytes.Repeat([]byte(" "), 1<<16))} {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPut, path, bytes.NewBufferString(raw)))
		if w.Code != 400 {
			t.Fatalf("accepted malformed credentials, status=%d", w.Code)
		}
	}
	secrets, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(secrets.Items) != 0 {
		t.Fatal("invalid request wrote secrets", err)
	}
}
