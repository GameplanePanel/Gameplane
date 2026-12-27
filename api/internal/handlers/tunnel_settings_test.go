package handlers

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func TestTunnelEnableChecksCredentialInPreviewAndBothSavePaths(t *testing.T) {
	for _, route := range []string{"section", "generic"} {
		for _, scenario := range []string{"valid", "missing", "different provider", "disable without secret"} {
			t.Run(route+"/"+scenario, func(t *testing.T) {
				f := resourceDefaultsFixture(t)
				ns := f.src.GetNamespace()
				turnOn := scenario != "disable without secret"
				valid := scenario == "valid"
				secret := ownedTunnelAuthSecret(ns, f.src.GetName(), string(f.src.GetUID()), map[string]string{"token": "current"})
				tunnel := disabledFRP()
				tunnel["credentialsSecretRef"] = map[string]any{"name": secret.Name}
				tunnel["enabled"] = !turnOn
				_ = unstructured.SetNestedMap(f.src.Object, tunnel, "spec", "networking", "tunnel")
				f.persistSource(t)
				if valid || scenario == "different provider" {
					if !valid {
						secret.Data = map[string][]byte{"authKey": []byte("wrong")}
					}
					if _, err := f.k.Typed.CoreV1().Secrets(ns).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
					gvr := schema.GroupVersionResource{Version: "v1", Resource: "secrets"}
					if _, err := f.k.Dynamic.Resource(gvr).Namespace(ns).Create(t.Context(), ownedServerInput("Secret", secret.Name, f.src), metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				url := "/servers/arena/settings/networking"
				var payload any = sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"tunnel.enabled": turnOn}}
				op := "PUT /servers/{name}/settings/networking"
				if route == "generic" {
					next := f.src.DeepCopy()
					_ = unstructured.SetNestedField(next.Object, turnOn, "spec", "networking", "tunnel", "enabled")
					url, payload, op = "/servers/arena", next, "PUT /servers/{name}"
				}
				p := previewRequest{Action: "settings.networking.edit", Selector: sa.Selector{Field: "tunnel.enabled"}, Operation: sa.Operation{Transport: "HTTP", Name: op}, Value: turnOn}
				rr := doWithUser(t, f.router, "POST", "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{p}}, f.u)
				var out []access.Decision
				allow := valid || !turnOn
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &out) != nil || len(out) != 1 || (out[0].Status == access.Permitted) != allow {
					t.Fatalf("preview %d %s", rr.Code, rr.Body)
				}
				rr = doWithUser(t, f.router, "PUT", url, payload, f.u)
				if allow && rr.Code != 200 || !allow && rr.Code != 403 {
					t.Fatalf("save %d %s", rr.Code, rr.Body)
				}
				live, err := f.k.GetServer(t.Context(), ns, "arena")
				if err != nil {
					t.Fatal(err)
				}
				enabled, _, err := unstructured.NestedBool(live.Object, "spec", "networking", "tunnel", "enabled")
				if err != nil || enabled != (turnOn && allow) || strAt(live, "spec", "networking", "tunnel", "credentialsSecretRef", "name") != secret.Name {
					t.Fatalf("unexpected tunnel change: %v %v", live.Object["spec"], err)
				}
			})
		}
	}
}

func TestTunnelCredentialStatusAndMutationsUseTheSavedProvider(t *testing.T) {
	for _, tc := range []struct {
		name, block                 string
		configured, replace, remove bool
	}{
		{"ready", "", true, true, true},
		{"no provider", "", false, false, false},
		{"missing recipient", "", false, false, true},
		{"wrong provider key", "", false, true, true},
		{"empty key", "", false, true, true},
		{"mask", "", false, true, true},
		{"missing secret", "", false, true, true},
		{"no reference", "", false, true, false},
		{"other reference", "", false, false, false},
		{"enabled", "", true, true, false},
		{"immutable", "", true, false, true},
		{"wrong owner", "", false, false, false},
		{"replace only", "tunnelCredentials.remove", true, true, false},
		{"remove only", "tunnelCredentials.replace", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			rt, u, k, gs := inlineTestPlacement(t, "servers:read", "servers:write")
			ns := gs.GetNamespace()
			sec := ownedTunnelAuthSecret(ns, gs.GetName(), string(gs.GetUID()), map[string]string{"token": "previous", "authKey": "unrelated"})
			tunnel := disabledFRP()
			tunnel["credentialsSecretRef"] = map[string]any{"name": sec.Name}
			switch tc.name {
			case "no provider":
				tunnel = nil
			case "missing recipient":
				delete(tunnel, "frp")
			case "wrong provider key":
				delete(sec.Data, "token")
			case "empty key":
				sec.Data["token"] = nil
			case "mask":
				sec.Data["token"] = []byte(configRedactedMarker)
			case "no reference":
				delete(tunnel, "credentialsSecretRef")
			case "other reference":
				tunnel["credentialsSecretRef"] = map[string]any{"name": "other"}
			case "enabled":
				tunnel["enabled"] = true
			case "immutable":
				immutable := true
				sec.Immutable = &immutable
			case "wrong owner":
				sec.OwnerReferences[0].UID = "prior"
			}
			if tunnel != nil {
				if err := unstructured.SetNestedMap(gs.Object, tunnel, "spec", "networking", "tunnel"); err != nil {
					t.Fatal(err)
				}
				if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns).Update(ctx, gs, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.name != "missing secret" && tc.name != "no reference" && tc.name != "no provider" {
				if _, err := k.Typed.CoreV1().Secrets(ns).Create(ctx, sec, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.block != "" {
				if err := blockContentAction(ctx, rt, u.ID, tc.block); err != nil {
					t.Fatal(err)
				}
			}
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			MountTunnelCredentials(r, rt.Registry)
			const path = "/servers/arena:tunnel-credentials?expectedUid=server-uid&resourceVersion=37"
			rr := doWithUser(t, r, http.MethodGet, path, nil, u)
			var got map[string]bool
			want := map[string]bool{"configured": tc.configured, "canReplace": tc.replace, "canRemove": tc.remove}
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("status %d %s, want only %v", rr.Code, rr.Body, want)
			}
			other := putReq{Provider: "tailscale", Values: map[string]string{"authKey": "wrong-recipient"}}
			if rr := doWithUser(t, r, http.MethodPut, path, other, u); rr.Code != 403 {
				t.Fatalf("new recipient accepted: %d %s", rr.Code, rr.Body)
			}
			if !tc.replace {
				replace := putReq{Provider: "frp", Values: map[string]string{"token": "replacement"}}
				if rr := doWithUser(t, r, http.MethodPut, path, replace, u); rr.Code < 400 {
					t.Fatalf("unexpected replacement: %d", rr.Code)
				}
			}
			if tc.name != "no reference" && tc.name != "no provider" {
				rr := doWithUser(t, r, http.MethodDelete, path, nil, u)
				if (rr.Code == 204) != tc.remove {
					t.Fatalf("remove=%t, got %d %s", tc.remove, rr.Code, rr.Body)
				}
			}
		})
	}
}
