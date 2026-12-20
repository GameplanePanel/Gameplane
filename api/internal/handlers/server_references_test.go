package handlers

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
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
				k := fakeKubeClient(live, input, redactTemplate())
				desired := live.DeepCopy()
				desired.Object["spec"].(map[string]any)["env"] = []any{map[string]any{"name": "OPTION", "valueFrom": map[string]any{key: map[string]any{"name": "settings", "key": "setting"}}}}
				previous := live
				if tc == "creation" {
					previous = nil
				}
				rt := fakeWorkloadRuntime(t, k, scope.DefaultCluster)
				actor := workloadTestActor(t, rt.Store, "input-admin", "admin")
				ctx := auth.WithUser(access.WithRuntime(t.Context(), rt), actor)
				b, err := rt.RecoveryBinding(ctx, actor.ID, scope.DefaultCluster, live.GetNamespace(), live.GetName(), string(live.GetUID()))
				if err != nil {
					t.Fatal(err)
				}
				err = validateAndProtectGameServer(access.WithBinding(ctx, b), k, scope.DefaultCluster, live.GetNamespace(), live.GetName(), desired, previous)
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
	router := newTunnelCredsRouter(t, k)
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

func savedFRP(t *testing.T, k *kube.Client, gs *unstructured.Unstructured) {
	t.Helper()
	if err := unstructured.SetNestedMap(gs.Object, disabledFRP(), "spec", "networking", "tunnel"); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func disabledFRP() map[string]any {
	return map[string]any{"provider": "frp", "enabled": false, "frp": map[string]any{
		"serverAddr": "relay.example", "remotePorts": []any{map[string]any{"name": "game", "remotePort": int64(8443)}},
	}}
}

func TestTunnelRotationDoesNotOverrideRemovalBlock(t *testing.T) {
	rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
	savedFRP(t, k, gs)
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
	router := newTunnelCredsRouter(t, k)
	for _, query := range []string{"expectedUid=", "expectedUid=authorized&expectedUid=stale", "resourceVersion=", "resourceVersion=10&resourceVersion=9", "resourceVersion=%XX"} {
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			status, _ := doTunnelReq(t, router, method, path+"?"+query, putReq{Provider: "frp", Values: map[string]string{"token": "fresh"}})
			if status < 400 {
				t.Fatalf("%s %s accepted (%d)", method, query, status)
			}
		}
	}
	for _, raw := range []string{body + body, body + string(bytes.Repeat([]byte(" "), 1<<16)),
		`{"provider":"tailscale","Provider":"frp","values":{"token":"fresh"}}`,
		`{"provider":"frp","values":{"token":"a","token":"fresh"}}`,
		`{"provider":"frp","values":{"token":"__gameplane_redacted__"}}`} {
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

func serverEnvFromSecret(name string) map[string]any {
	return map[string]any{"name": "CUSTOM", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": name, "key": "login"}}}
}

func TestTunnelWriteRechecksTheOriginalSession(t *testing.T) {
	for _, change := range []string{"current", "logout", "password reset"} {
		t.Run(change, func(t *testing.T) {
			rt, actor, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
			savedFRP(t, k, gs)
			assignCreatedSecretIdentity(k)
			ctx := t.Context()
			sessions := auth.NewSessionStore(rt.Store)
			cookie, csrf, err := sessions.Create(ctx, actor.ID)
			if err != nil {
				t.Fatal(err)
			}
			router := chi.NewRouter()
			router.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(rt, nil))
			MountTunnelCredentials(router, rt.Registry)
			input := &ownerRequestReader{reader: strings.NewReader(`{"provider":"frp","values":{"token":"replacement"}}`), before: func() {
				switch change {
				case "logout":
					_, err = rt.Store.DB.ExecContext(ctx, "DELETE FROM sessions WHERE user_id=?", actor.ID)
				case "password reset":
					_, err = rt.Store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", actor.ID)
				}
				if err != nil {
					t.Fatal(err)
				}
				// A different login for the same account cannot stand in for the first.
				if _, _, err := sessions.Create(ctx, actor.ID); err != nil {
					t.Fatal(err)
				}
			}}
			req := httptest.NewRequestWithContext(ctx, http.MethodPut, "/servers/arena:tunnel-credentials", input)
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: cookie})
			req.Header.Set("X-Gameplane-CSRF", csrf)
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			if input.before != nil {
				t.Fatal("handler did not read the request")
			}
			obj, err := k.GetServer(ctx, gs.GetNamespace(), gs.GetName())
			if err != nil {
				t.Fatal(err)
			}
			ref := strAt(obj, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
			secret, err := k.Typed.CoreV1().Secrets(gs.GetNamespace()).Get(ctx, "arena-tunnel-auth", metav1.GetOptions{})
			if change == "current" {
				if rr.Code != http.StatusNoContent || err != nil || ref != secret.Name || secret.StringData["token"] != "replacement" {
					t.Fatalf("valid rotation: response=%d ref=%q err=%v", rr.Code, ref, err)
				}
			} else if rr.Code != http.StatusForbidden || ref != "" || !apierrors.IsNotFound(err) {
				t.Fatalf("revoked session: response=%d ref=%q err=%v", rr.Code, ref, err)
			}
		})
	}
}

func TestTunnelWriteRechecksAuthorityAfterBody(t *testing.T) {
	f := aliasFixture(t)
	_ = unstructured.SetNestedMap(f.src.Object, disabledFRP(), "spec", "networking", "tunnel")
	f.persistSource(t)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(f.rt, nil))
	MountTunnelCredentials(r, f.rt.Registry)
	ctx := auth.WithUser(t.Context(), f.u)
	body := &ownerRequestReader{reader: strings.NewReader(`{"provider":"frp","values":{"token":"replacement"}}`), before: func() {
		if err := blockContentAction(ctx, f.rt, f.u.ID, "tunnelCredentials.replace"); err != nil {
			t.Fatal(err)
		}
	}}
	req := httptest.NewRequestWithContext(ctx, http.MethodPut, "/servers/arena:tunnel-credentials", body)
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	if body.before != nil || rr.Code != 403 {
		t.Fatalf("revocation %d %s", rr.Code, rr.Body)
	}
	if _, err := f.k.Typed.CoreV1().Secrets(f.src.GetNamespace()).Get(ctx, "arena-tunnel-auth", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("unexpected credential creation %v", err)
	}
}

func TestGenericEnvironmentChecksActualSecretPurpose(t *testing.T) {
	t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", "custom-host-key")
	for _, scenario := range []string{"app", "custom-host-key", "gameplane-sftp-service-token", "arena-config", "arena-agent-tls", "arena-curseforge-key", "arena-tunnel-auth", "current-tunnel", "provider", "rcon", "ssh", "label", "unchanged", "move", "change-key", "dual", "duplicate-source"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			name := scenario
			var secretType string
			var labels map[string]string
			switch scenario {
			case "app":
				secretType = "kubernetes.io/basic-auth"
			case "current-tunnel":
				_ = unstructured.SetNestedField(f.src.Object, name, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
			case "provider":
				providers, _, _ := unstructured.NestedSlice(f.tmpl.Object, "spec", "capabilities", "mods", "registry", "providers")
				providers[0].(map[string]any)["credentialsSecretRef"] = map[string]any{"name": name}
				_ = unstructured.SetNestedSlice(f.tmpl.Object, providers, "spec", "capabilities", "mods", "registry", "providers")
			case "rcon":
				_ = unstructured.SetNestedField(f.tmpl.Object, name, "spec", "rcon", "passwordSecretRef", "name")
			case "ssh":
				secretType = "kubernetes.io/ssh-auth"
			case "label":
				labels = map[string]string{"gameplane.local/cluster-kubeconfig": "remote"}
			case "unchanged", "move", "change-key", "dual":
				name = "arena-tunnel-auth"
				old := []any{serverEnvFromSecret(name)}
				_ = unstructured.SetNestedSlice(f.src.Object, old, "spec", "env")
				if scenario == "dual" {
					_ = unstructured.SetNestedField(f.src.Object, name, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
				}
			}
			if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			f.persistSource(t)
			secret := ownedServerInput("Secret", name, f.src)
			secret.Object["type"] = secretType
			secret.SetLabels(labels)
			gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
			if _, err := f.k.Dynamic.Resource(gvr).Namespace(f.src.GetNamespace()).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			next := f.src.DeepCopy()
			entry := serverEnvFromSecret(name)
			env := []any{entry}
			switch scenario {
			case "move":
				env = []any{map[string]any{"name": "FIRST", "value": "example"}, entry}
			case "change-key":
				_ = unstructured.SetNestedField(entry, "token", "valueFrom", "secretKeyRef", "key")
			case "duplicate-source":
				_ = unstructured.SetNestedField(entry, "metadata.name", "valueFrom", "fieldRef", "fieldPath")
			case "dual":
				_ = unstructured.SetNestedField(next.Object, true, "spec", "networking", "tunnel", "enabled")
			}
			_ = unstructured.SetNestedSlice(next.Object, env, "spec", "env")
			next.SetLabels(map[string]string{"group": "reviewed"})
			want := 403
			if scenario == "app" || scenario == "unchanged" {
				want = 200
			}
			if rr := doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u); rr.Code != want {
				t.Fatalf("write %d, want %d %s", rr.Code, want, rr.Body)
			}
		})
	}
}

func TestTunnelCredentialsCannotRepurposeEnvironmentSecret(t *testing.T) {
	for _, condition := range []string{"env", "gateway", "rcon", "granted"} {
		t.Run(condition, func(t *testing.T) {
			f := aliasFixture(t)
			sec := ownedTunnelAuthSecret(f.src.GetNamespace(), "arena", string(f.src.GetUID()), map[string]string{"token": "retained"})
			_ = unstructured.SetNestedMap(f.src.Object, disabledFRP(), "spec", "networking", "tunnel")
			_ = unstructured.SetNestedField(f.src.Object, sec.Name, "spec", "networking", "tunnel", "credentialsSecretRef", "name")
			switch condition {
			case "env":
				_ = unstructured.SetNestedSlice(f.src.Object, []any{serverEnvFromSecret(sec.Name)}, "spec", "env")
			case "gateway":
				sec.Labels = map[string]string{clusterGatewayLabel: "true"}
			case "granted":
				sec.Annotations = map[string]string{"gameplane.local/rcon-server-server-uid": "password"}
			case "rcon":
				_ = unstructured.SetNestedField(f.tmpl.Object, sec.Name, "spec", "rcon", "passwordSecretRef", "name")
				if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			f.persistSource(t)
			secrets := f.k.Typed.CoreV1().Secrets(f.src.GetNamespace())
			if _, err := secrets.Create(t.Context(), sec, metav1.CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(f.rt, nil))
			MountTunnelCredentials(r, f.rt.Registry)
			for _, method := range []string{"GET", "PUT", "DELETE"} {
				rr := doWithUser(t, r, method, "/servers/arena:tunnel-credentials", putReq{Provider: "frp", Values: map[string]string{"token": "changed"}}, f.u)
				if method == "GET" {
					if rr.Code != 200 || !bytes.Contains(rr.Body.Bytes(), []byte(`"configured":false`)) {
						t.Fatalf("presence %d %s", rr.Code, rr.Body)
					}
				} else if rr.Code < 400 {
					t.Fatalf("allowed %s on alias", method)
				}
			}
			got, err := secrets.Get(t.Context(), sec.Name, metav1.GetOptions{})
			if err != nil || string(got.Data["token"]) != "retained" || got.StringData["token"] != "" {
				t.Fatal("service credential changed", err)
			}
		})
	}
}
