package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"
)

func (f *initialContentFixture) saveTemplate(t *testing.T) {
	t.Helper()
	if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func protectedTemplateFixture(t *testing.T) *initialContentFixture {
	t.Helper()
	f := aliasFixture(t)
	f.tmpl.SetResourceVersion("51")
	f.tmpl.SetAnnotations(map[string]string{"kubectl.kubernetes.io/last-applied-configuration": "private-manifest"})
	fields, _, _ := unstructured.NestedSlice(f.tmpl.Object, "spec", "configSchema")
	row := fields[len(fields)-1].(map[string]any)
	row["type"], row["default"], row["enum"] = "enum", "private-default", []any{"private-default", "private-extra"}
	row["contentControl"], row["removalOnly"], row["placeholder"] = "spoofed", true, "private-placeholder"
	_ = unstructured.SetNestedSlice(f.tmpl.Object, fields, "spec", "configSchema")
	credential := func(value string) []any {
		return []any{map[string]any{"name": "CF_API_KEY", "value": value}, map[string]any{"name": "PUBLIC", "value": "public-choice"}}
	}
	_ = unstructured.SetNestedSlice(f.tmpl.Object, credential("private-template"), "spec", "env")
	versions, _, _ := unstructured.NestedSlice(f.tmpl.Object, "spec", "versions")
	versions[0].(map[string]any)["env"] = credential("private-version")
	_ = unstructured.SetNestedSlice(f.tmpl.Object, versions, "spec", "versions")
	custom := customRule()
	custom["loaders"].([]any)[0].(map[string]any)["env"] = credential("private-loader")
	_ = unstructured.SetNestedMap(f.tmpl.Object, custom, "spec", "customVersion")
	providers, _, _ := unstructured.NestedSlice(f.tmpl.Object, "spec", "capabilities", "mods", "registry", "providers")
	providers[1].(map[string]any)["modpacks"].(map[string]any)["env"] = credential("private-pack")
	_ = unstructured.SetNestedSlice(f.tmpl.Object, providers, "spec", "capabilities", "mods", "registry", "providers")
	f.saveTemplate(t)
	f.grant(t, "templates:edit")
	return f
}

func TestTemplateCatalogProtectsLiteralCredentialsAndRoundTripsDisplayEdits(t *testing.T) {
	f := protectedTemplateFixture(t)
	var shown unstructured.Unstructured
	for _, path := range []string{"/templates", "/templates/game", "/servers/arena/template"} {
		rr := doWithUser(t, f.router, http.MethodGet, path, nil, f.u)
		body := rr.Body.String()
		if rr.Code != 200 || strings.Contains(body, "private-") || strings.Contains(body, "spoofed") || strings.Contains(body, "removalOnly") {
			t.Fatalf("%s %d %s", path, rr.Code, body)
		}
		if path == "/templates/game" {
			if err := json.Unmarshal(rr.Body.Bytes(), &shown); err != nil || !strings.Contains(body, "public-choice") || !strings.Contains(body, configRedactedMarker) {
				t.Fatalf("catalog %v %s", err, body)
			}
		}
	}
	_ = unstructured.SetNestedField(shown.Object, "Renamed", "spec", "displayName")
	rr := doWithUser(t, f.router, http.MethodPut, "/templates/game", &shown, f.u)
	if rr.Code != 200 || strings.Contains(rr.Body.String(), "private-") {
		t.Fatalf("display edit %d %s", rr.Code, rr.Body)
	}
	saved, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(saved.Object)
	if err != nil || strAt(saved, "spec", "displayName") != "Renamed" || strings.Contains(string(raw), configRedactedMarker) || strings.Contains(string(raw), "spoofed") {
		t.Fatalf("saved template %s %v", raw, err)
	}
	for _, key := range []string{"private-template", "private-pack", "private-version", "private-loader", "private-default", "private-extra", "private-placeholder"} {
		if !strings.Contains(string(raw), key) {
			t.Fatalf("lost %s", key)
		}
	}
}

func TestLegacyRCONFieldAndEnvRemainWriteOnly(t *testing.T) {
	for _, name := range []string{"admin_key", "ALIAS"} {
		t.Run(name, func(t *testing.T) {
			f := aliasFixture(t)
			_ = unstructured.SetNestedField(f.tmpl.Object, "admin_key", "spec", "rcon", "passwordEnv")
			field := map[string]any{"name": name, "type": "string", "default": "private-default"}
			if name != "admin_key" {
				field["envName"] = "admin_key"
			}
			_ = unstructured.SetNestedSlice(f.tmpl.Object, []any{field}, "spec", "configSchema")
			f.saveTemplate(t)
			_ = unstructured.SetNestedField(f.src.Object, "private-config", "spec", "config", name)
			setEnvVars(f.src, []envKV{{Name: "admin_key", Value: "private-raw"}})
			f.persistSource(t)
			for _, path := range []string{"/templates/game", "/servers/arena", "/servers/arena/settings/game", "/servers/arena/settings/environment"} {
				rr := doWithUser(t, f.router, "GET", path, nil, f.u)
				if rr.Code != 200 || !strings.Contains(rr.Body.String(), configRedactedMarker) || strings.Contains(rr.Body.String(), "private-") {
					t.Fatalf("read %s %d %s", path, rr.Code, rr.Body)
				}
				if strings.Contains(path, "settings/") && !strings.Contains(rr.Body.String(), `"kind":"password"`) {
					t.Fatal("unmasked control", rr.Body)
				}
			}
			fields := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{name: "new-password"}}
			if rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/game", fields, f.u); rr.Code != 200 || strings.Contains(rr.Body.String(), "new-password") {
				t.Fatalf("password update %d %s", rr.Code, rr.Body)
			}
			got, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), f.src.GetName())
			if err != nil || strAt(got, "spec", "config", name) != "new-password" {
				t.Fatal("omitted password update", err)
			}
		})
	}
}

func TestRawPasswordAliasesStayOutOfNewAndChangedEnvironments(t *testing.T) {
	for _, kind := range []string{"rcon", "password"} {
		t.Run(kind, func(t *testing.T) {
			f := aliasFixture(t)
			field := map[string]any{"name": "PASSWORD", "type": "password", "envName": "private_key", "default": "private-default"}
			if kind == "rcon" {
				field["type"] = "string"
				_ = unstructured.SetNestedField(f.tmpl.Object, "private_key", "spec", "rcon", "passwordEnv")
			}
			_ = unstructured.SetNestedSlice(f.tmpl.Object, []any{field, map[string]any{"name": "sibling", "envName": "private_key", "type": "string", "placeholder": "private-hint"}}, "spec", "configSchema")
			setEnvVars(f.tmpl, []envKV{{Name: "private_key", Value: ""}})
			f.saveTemplate(t)
			setEnvVars(f.src, []envKV{{Name: "private_key", Value: "private-raw"}})
			f.persistSource(t)
			f.create(t, false)
			rr := doWithUser(t, f.router, "POST", "/servers/arena:clone", map[string]any{"newName": "copy"}, f.u)
			if rr.Code != 403 {
				t.Fatalf("clone %d %s", rr.Code, rr.Body)
			}
			f.requireCopy(t, false)
			f.requireCSI(t, "legacy-alias")
			for _, path := range []string{"/templates/game", "/servers/arena"} {
				rr = doWithUser(t, f.router, "GET", path, nil, f.u)
				if rr.Code != 200 || strings.Contains(rr.Body.String(), "private-") || !strings.Contains(rr.Body.String(), configRedactedMarker) {
					t.Fatalf("read %s %d %s", path, rr.Code, rr.Body)
				}
				if path == "/templates/game" {
					if !strings.Contains(rr.Body.String(), `"value":""`) {
						t.Fatal("lost empty template fallback", rr.Body)
					}
					continue
				}
				var saved unstructured.Unstructured
				if err := json.Unmarshal(rr.Body.Bytes(), &saved); err != nil {
					t.Fatal(err)
				}
				rr = doWithUser(t, f.router, "PUT", path, &saved, f.u)
				if rr.Code != 200 || strings.Contains(rr.Body.String(), "private-") {
					t.Fatalf("round trip %d %s", rr.Code, rr.Body)
				}
			}
			for _, rows := range [][]envKV{nil, {{Name: "private_key", Value: "replaced"}}, {{Name: "OTHER", Value: "open"}, {Name: "private_key", Value: "private-raw"}}} {
				next := f.src.DeepCopy()
				unstructured.RemoveNestedField(next.Object, "spec", "env")
				setEnvVars(next, rows)
				if rr = doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u); rr.Code != 403 {
					t.Fatalf("raw change %d %s", rr.Code, rr.Body)
				}
			}
		})
	}
}

func TestTemplateKeyChangesRequireExactAuthorityAndRecipient(t *testing.T) {
	for _, scenario := range []string{"retain", "move", "replace", "missing-read", "missing-replace", "wrong-uid", "stale", "remove", "missing-remove", "delete", "delete-denied", "revoked", "forged-marker"} {
		t.Run(scenario, func(t *testing.T) {
			f := protectedTemplateFixture(t)
			f.grant(t, "templates:admin", "templates:create", "templates:delete")
			if scenario != "missing-read" {
				f.grant(t, "config:modRegistries:read")
			}
			if scenario != "missing-replace" {
				f.grant(t, "config:modRegistries:replaceCredential")
			}
			if scenario != "missing-remove" && scenario != "delete-denied" {
				f.grant(t, "config:modRegistries:removeCredential")
			}
			next := f.tmpl.DeepCopy()
			key := "rotated"
			if scenario == "remove" || scenario == "missing-remove" {
				key = ""
			}
			if scenario == "retain" || scenario == "move" || scenario == "wrong-uid" || scenario == "stale" || scenario == "forged-marker" {
				rr := doWithUser(t, f.router, http.MethodGet, "/templates/game", nil, f.u)
				next = &unstructured.Unstructured{}
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), next) != nil {
					t.Fatalf("read %d %s", rr.Code, rr.Body)
				}
			} else {
				data, err := json.Marshal(next)
				if err != nil {
					t.Fatal(err)
				}
				next = &unstructured.Unstructured{}
				if err = json.Unmarshal([]byte(strings.ReplaceAll(string(data), "private-", key+"-")), next); err != nil {
					t.Fatal(err)
				}
				if key == "" {
					unstructured.RemoveNestedField(next.Object, "spec", "env")
					unstructured.RemoveNestedField(next.Object, "spec", "configSchema")
					unstructured.RemoveNestedField(next.Object, "spec", "versions")
					unstructured.RemoveNestedField(next.Object, "spec", "customVersion")
					unstructured.RemoveNestedField(next.Object, "spec", "capabilities", "mods", "registry")
				}
			}
			method, path, want := "PUT", "/templates/game", 403
			switch scenario {
			case "retain":
				_ = unstructured.SetNestedField(next.Object, "untrusted", "spec", "image")
			case "move":
				rows, _, _ := unstructured.NestedSlice(next.Object, "spec", "env")
				rows[0].(map[string]any)["name"] = "PUBLIC_KEY"
				_ = unstructured.SetNestedSlice(next.Object, rows, "spec", "env")
			case "wrong-uid":
				next.SetUID("replacement")
			case "stale":
				next.SetResourceVersion("50")
			case "replace", "remove":
				want = 200
			case "delete", "delete-denied":
				method = "DELETE"
				if scenario == "delete" {
					want = 204
				}
			case "revoked":
				if _, err := f.rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='config:modRegistries:replaceCredential'"); err != nil {
					t.Fatal(err)
				}
			case "forged-marker":
				method, path = "POST", "/templates"
				next.SetName("forged")
				next.SetUID("")
				next.SetResourceVersion("")
			}
			rr := doWithUser(t, f.router, method, path, next, f.u)
			if rr.Code != want || strings.Contains(rr.Body.String(), "rotated-") || strings.Contains(rr.Body.String(), "private-") {
				t.Fatalf("write %d want %d %s", rr.Code, want, rr.Body)
			}
			if want != 204 {
				saved, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Get(t.Context(), "game", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				rows, _, _ := unstructured.NestedSlice(saved.Object, "spec", "env")
				if scenario == "remove" && len(rows) != 0 || scenario == "replace" && (len(rows) == 0 || rows[0].(map[string]any)["value"] != "rotated-template") ||
					want == 403 && (len(rows) == 0 || rows[0].(map[string]any)["value"] != "private-template") {
					t.Fatalf("stored values %+v", rows)
				}
			}
		})
	}
}

func TestTemplateRCONInputsRetainExactGrantKey(t *testing.T) {
	tmpl := modpackTestTemplate("game")
	for _, key := range []string{"password", "Game.Console", "server_password"} {
		ref := map[string]any{"name": "app-login", "key": key}
		if err := unstructured.SetNestedMap(tmpl.Object, ref, "spec", "rcon", "passwordSecretRef"); err != nil {
			t.Fatal(err)
		}
		inputs, valid := templateCredentialInputs(tmpl)
		if !valid || inputs.links["rcon"] != "app-login" || inputs.rconKey != key {
			t.Fatalf("lost RCON reference or key for %q", key)
		}
	}
	for _, key := range []string{"", "bad/key", "untrimmed "} {
		_ = unstructured.SetNestedField(tmpl.Object, key, "spec", "rcon", "passwordSecretRef", "key")
		if _, valid := templateCredentialInputs(tmpl); valid {
			t.Fatalf("accepted invalid RCON key %q", key)
		}
	}
}

func TestTemplateSecretLinksCheckDutyAndLivePurpose(t *testing.T) {
	for _, purpose := range []string{"provider", "rcon"} {
		for _, condition := range []string{"missing", "allowed", "owner", "role", "reserved", "cross-link", "env-link", "previous-recipient", "rcon-grant", "generated-grant"} {
			t.Run(purpose+"/"+condition, func(t *testing.T) {
				f := aliasFixture(t)
				f.tmpl.SetResourceVersion("70")
				f.grant(t, "templates:edit", "config:modRegistries:read")
				if condition != "role" || purpose == "provider" {
					f.grant(t, "templates:admin")
				}
				if condition != "role" {
					f.grant(t, "config:modRegistries:replaceCredential")
				}
				name := "app-login"
				if condition == "reserved" {
					name = "gameplane-sftp-service-token"
				}
				if condition == "generated-grant" {
					name = "arena-rcon"
				}
				if condition != "missing" {
					secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: f.src.GetNamespace(), Name: name, UID: "credential"}}
					if purpose == "rcon" || condition == "rcon-grant" || condition == "generated-grant" {
						secret.Annotations = map[string]string{"gameplane.local/rcon-server-server-uid": "password"}
						if condition == "rcon-grant" {
							secret.Annotations["gameplane.local/rcon-server-server-uid"] = "different-key"
						}
					}
					if condition == "generated-grant" {
						secret.OwnerReferences = ownedServerInput("Secret", name, f.src).GetOwnerReferences()
					}
					if condition == "owner" {
						secret.OwnerReferences = []metav1.OwnerReference{{Kind: "GameServer", Name: "neighbor", UID: "sibling", APIVersion: gameServerAPIVersion}}
					}
					if _, err := f.k.Typed.CoreV1().Secrets(f.src.GetNamespace()).Create(t.Context(), secret, metav1.CreateOptions{}); err != nil {
						t.Fatal(err)
					}
				}
				if condition == "env-link" {
					_ = unstructured.SetNestedSlice(f.src.Object, []any{serverEnvFromSecret(name)}, "spec", "env")
				}
				f.persistSource(t)
				next := f.tmpl.DeepCopy()
				if purpose == "rcon" || condition == "cross-link" {
					_ = unstructured.SetNestedMap(next.Object, map[string]any{"name": name, "key": "password"}, "spec", "rcon", "passwordSecretRef")
				}
				if purpose == "provider" || condition == "cross-link" {
					providers, _, _ := unstructured.NestedSlice(next.Object, "spec", "capabilities", "mods", "registry", "providers")
					providers[0].(map[string]any)["credentialsSecretRef"] = map[string]any{"name": name}
					_ = unstructured.SetNestedSlice(next.Object, providers, "spec", "capabilities", "mods", "registry", "providers")
				}
				if condition == "previous-recipient" {
					f.tmpl = next.DeepCopy()
					_ = unstructured.SetNestedField(next.Object, "another-recipient", "spec", "image")
				}
				f.saveTemplate(t)
				want := 403
				if purpose == "provider" && condition == "missing" || purpose == "rcon" && condition == "generated-grant" || condition == "allowed" {
					want = 200
				}
				rr := doWithUser(t, f.router, "PUT", "/templates/game", next, f.u)
				if rr.Code != want {
					t.Fatalf("write %d want %d %s", rr.Code, want, rr.Body)
				}
			})
		}
	}
}

func TestTemplateUpdateRejectsUnpinnedCredentialReclassification(t *testing.T) {
	for _, scenario := range []string{"raw", "config", "partial", "available", "revoked"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			f.tmpl.SetResourceVersion("71")
			f.saveTemplate(t)
			f.grant(t, "templates:admin", "templates:edit", "config:modRegistries:read", "config:modRegistries:replaceCredential", "config:modRegistries:removeCredential")
			switch scenario {
			case "raw":
				setEnvVars(f.src, []envKV{{Name: "CF_API_KEY", Value: "private-key"}})
			case "config":
				_ = unstructured.SetNestedField(f.src.Object, "private-key", "spec", "config", "TOKEN")
			case "partial":
				f.k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
					list := &unstructured.UnstructuredList{}
					list.SetContinue("next")
					return true, list, nil
				})
			}
			f.persistSource(t)
			next := f.tmpl.DeepCopy()
			unstructured.RemoveNestedField(next.Object, "spec", "capabilities", "mods", "registry")
			payload, err := json.Marshal(next)
			if err != nil {
				t.Fatal(err)
			}
			ctx := auth.WithUser(t.Context(), f.u)
			body := &ownerRequestReader{reader: strings.NewReader(string(payload)), before: func() {
				if scenario == "revoked" {
					if _, err := f.rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='templates:admin'"); err != nil {
						t.Fatal(err)
					}
				}
			}}
			req := httptest.NewRequestWithContext(ctx, "PUT", "/templates/game", body)
			rr := httptest.NewRecorder()
			f.router.ServeHTTP(rr, req)
			if scenario == "available" && rr.Code != 200 || scenario != "available" && rr.Code != 403 {
				t.Fatalf("template update %d %s", rr.Code, rr.Body)
			}
		})
	}
}
