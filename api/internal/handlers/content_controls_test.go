package handlers

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func aliasFixture(t *testing.T) *initialContentFixture {
	t.Helper()
	f := newInitialContentFixture(t)
	f.setContentSchema(t, true)
	fields, _, _ := unstructured.NestedSlice(f.tmpl.Object, "spec", "configSchema")
	fields = append(fields, map[string]any{"name": "TOKEN", "envName": "CF_API_KEY", "type": "string"})
	_ = unstructured.SetNestedSlice(f.tmpl.Object, fields, "spec", "configSchema")
	if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	unstructured.RemoveNestedField(f.src.Object, "spec", "mods")
	unstructured.RemoveNestedField(f.src.Object, "spec", "modpack")
	return f
}

func TestContentControlsRepresentOnlyAuthorizedClears(t *testing.T) {
	for _, denied := range []string{"", "content.packRemove", "power.restart"} {
		t.Run("block-"+denied, func(t *testing.T) {
			f := aliasFixture(t)
			_ = unstructured.SetNestedMap(f.src.Object, map[string]any{"PACK": "legacy", "LAUNCH": "Map?listen"}, "spec", "config")
			f.persistSource(t)
			if denied != "" {
				if err := blockContentAction(t.Context(), f.rt, f.u.ID, denied); err != nil {
					t.Fatal(err)
				}
			}
			for _, section := range []string{"game", "environment"} {
				rr := doWithUser(t, f.router, "GET", "/servers/arena/settings/"+section, nil, f.u)
				var page sectionData
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &page) != nil {
					t.Fatalf("%s %d %s", section, rr.Code, rr.Body)
				}
				pack, args, token := page.Controls["PACK"], page.Controls["LAUNCH"], page.Controls["TOKEN"]
				if pack.ContentControl != "modpack" || pack.Editable != (denied == "") || pack.RemovalOnly != pack.Editable ||
					args.ContentControl != "appendMods" || !args.Editable || args.RemovalOnly ||
					token.ContentControl != "protected" || token.Kind != "password" || token.Editable || token.RemovalOnly {
					t.Fatalf("%s metadata %+v", section, page.Controls)
				}
			}
			fields := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"PACK": nil}}
			rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/game", fields, f.u)
			if denied == "" && rr.Code != 200 || denied != "" && rr.Code != 403 {
				t.Fatalf("clear %d %s", rr.Code, rr.Body)
			}
			got, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
			if err != nil || (strAt(got, "spec", "config", "PACK") == "legacy") != (denied != "") {
				t.Fatalf("incorrect clear %v %v", got, err)
			}
		})
	}
}

func TestProviderCredentialIsMaskedOnAllServerViews(t *testing.T) {
	f := aliasFixture(t)
	_ = unstructured.SetNestedField(f.src.Object, "sensitive-config", "spec", "config", "TOKEN")
	setEnvVars(f.src, []envKV{{Name: "CF_API_KEY", Value: "sensitive-env"}, {Name: "VISIBLE", Value: "unrelated"}})
	f.persistSource(t)
	var shown unstructured.Unstructured
	for _, path := range []string{"/servers", "/servers/arena", "/servers/arena/settings/game", "/servers/arena/settings/environment"} {
		rr := doWithUser(t, f.router, "GET", path, nil, f.u)
		if rr.Code != 200 || strings.Contains(rr.Body.String(), "sensitive-") || !strings.Contains(rr.Body.String(), configRedactedMarker) {
			t.Fatalf("%s %d %s", path, rr.Code, rr.Body)
		}
		if path == "/servers/arena" {
			if err := json.Unmarshal(rr.Body.Bytes(), &shown); err != nil || !strings.Contains(rr.Body.String(), "unrelated") {
				t.Fatalf("read %v %s", err, rr.Body)
			}
		}
	}
	for _, path := range []string{"game", "environment"} {
		fields := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"TOKEN": "replacement"}}
		if rr := doWithUser(t, f.router, "PUT", "/servers/arena/settings/"+path, fields, f.u); rr.Code != 403 {
			t.Fatalf("credential replacement %s %d %s", path, rr.Code, rr.Body)
		}
	}
	shown.SetLabels(map[string]string{"group": "east"})
	if rr := doWithUser(t, f.router, "PUT", "/servers/arena", &shown, f.u); rr.Code != 200 || strings.Contains(rr.Body.String(), "sensitive-") {
		t.Fatalf("unrelated edit %d %s", rr.Code, rr.Body)
	}
	got, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
	if err != nil {
		t.Fatal(err)
	}
	env, _, _ := unstructured.NestedSlice(got.Object, "spec", "env")
	if strAt(got, "spec", "config", "TOKEN") != "sensitive-config" || len(env) != 2 || env[0].(map[string]any)["value"] != "sensitive-env" {
		t.Fatalf("hidden data changed %+v", got)
	}
	for _, name := range []string{"OTHER", "CF_API_KEY"} {
		unstructured.RemoveNestedField(shown.Object, "spec", "env")
		setEnvVars(&shown, []envKV{{Name: name, Value: "replacement"}})
		if name == "OTHER" {
			setEnvVars(&shown, []envKV{{Name: name, Value: configRedactedMarker}})
		}
		if rr := doWithUser(t, f.router, "PUT", "/servers/arena", &shown, f.u); rr.Code != 403 {
			t.Fatalf("moved or replaced %s %d %s", name, rr.Code, rr.Body)
		}
	}
}

func (f *initialContentFixture) grant(t *testing.T, perms ...string) {
	t.Helper()
	for _, p := range perms {
		if _, err := f.rt.Store.DB.ExecContext(t.Context(), "INSERT INTO role_permissions(role_name, permission) VALUES (?, ?)", "inline-manager", p); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	f.u.Perms, err = auth.LoadPrimaryPerms(t.Context(), f.rt.Store.DB, f.u.ID)
	if err != nil {
		t.Fatal(err)
	}
}

func TestLegacyKeyRemovalRequiresCurrentPanelAndServerActions(t *testing.T) {
	for _, scenario := range []string{"allowed", "no-view", "no-removal", "revoked", "blocked", "raw-no-view", "raw-allowed"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			raw := strings.HasPrefix(scenario, "raw-")
			if raw {
				setEnvVars(f.src, []envKV{{Name: "CF_API_KEY", Value: "legacy"}})
			} else {
				_ = unstructured.SetNestedField(f.src.Object, "legacy", "spec", "config", "TOKEN")
			}
			f.persistSource(t)
			if !strings.HasSuffix(scenario, "no-view") {
				f.grant(t, "config:modRegistries:read")
			}
			if scenario != "no-removal" {
				f.grant(t, "config:modRegistries:removeCredential")
			}
			switch scenario {
			case "revoked":
				if _, err := f.rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='config:modRegistries:removeCredential'"); err != nil {
					t.Fatal(err)
				}
			case "blocked":
				if err := blockContentAction(t.Context(), f.rt, f.u.ID, "content.packRemove"); err != nil {
					t.Fatal(err)
				}
			}
			path := "/servers/arena/settings/game"
			var body any = sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"TOKEN": nil}}
			permitted := strings.HasSuffix(scenario, "allowed")
			if raw {
				path = "/servers/arena"
				next := f.src.DeepCopy()
				unstructured.RemoveNestedField(next.Object, "spec", "env")
				body = next
			} else {
				rr := doWithUser(t, f.router, "GET", path, nil, f.u)
				var page sectionData
				if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &page) != nil || page.Controls["TOKEN"].RemovalOnly != permitted {
					t.Fatalf("control %d %s", rr.Code, rr.Body)
				}
			}
			rr := doWithUser(t, f.router, "PUT", path, body, f.u)
			if permitted && rr.Code != 200 || !permitted && rr.Code != 403 {
				t.Fatalf("removal %d %s", rr.Code, rr.Body)
			}
		})
	}
}

func TestGenericSettingResetUsesDesiredMemory(t *testing.T) {
	for _, scenario := range []string{"add-memory", "remove-memory"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			field := map[string]any{"name": "HEAP", "required": true, "type": "string", "autoFromMemoryLimit": map[string]any{"percent": int64(50)}}
			_ = unstructured.SetNestedSlice(f.tmpl.Object, []any{field}, "spec", "configSchema")
			unstructured.RemoveNestedField(f.tmpl.Object, "spec", "resources")
			if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			_ = unstructured.SetNestedField(f.src.Object, "256M", "spec", "config", "HEAP")
			if scenario == "remove-memory" {
				_ = unstructured.SetNestedField(f.src.Object, "512Mi", "spec", "resources", "limits", "memory")
			}
			f.persistSource(t)
			next := f.src.DeepCopy()
			unstructured.RemoveNestedField(next.Object, "spec", "config", "HEAP")
			want := 403
			if scenario == "add-memory" {
				_ = unstructured.SetNestedField(next.Object, "512Mi", "spec", "resources", "limits", "memory")
				want = 200
			} else {
				unstructured.RemoveNestedField(next.Object, "spec", "resources")
			}
			if rr := doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u); rr.Code != want {
				t.Fatalf("memory change %d %s", rr.Code, rr.Body)
			}
		})
	}
}

func TestHistoricalTypedSettingsKeepFieldAndCredentialRestrictions(t *testing.T) {
	for _, scenario := range []string{"write", "owner", "blocked-view", "blocked-edit", "new-field", "security", "tunnel"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			section, field, want := "game", "CHANNEL", 403
			var value any = "stable"
			switch scenario {
			case "write":
				want = 200
			case "owner":
				if _, err := f.rt.Store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='inline-manager'"); err != nil {
					t.Fatal(err)
				}
				f.grant(t)
				f.src.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(f.u.ID, 10)})
			case "blocked-view", "blocked-edit":
				action := "settings.environment." + strings.TrimPrefix(scenario, "blocked-")
				if err := blockContentAction(t.Context(), f.rt, f.u.ID, action); err != nil {
					t.Fatal(err)
				}
				field = "LAUNCH"
			case "new-field":
				field = "UNDOCUMENTED"
			case "security":
				f.grant(t, "servers:security")
				if _, err := f.rt.Store.DB.ExecContext(t.Context(), "INSERT INTO workload_permission_targets(role_name,permission,target_uid) VALUES ('inline-manager','servers:security','fsGroup')"); err != nil {
					t.Fatal(err)
				}
				section, field, value = "security", "runAsUser", map[string]any{"value": 1000}
			case "tunnel":
				section, field = "networking", "tunnel.credentials"
			}
			f.persistSource(t)
			path := "/servers/arena/settings/" + section
			rr := doWithUser(t, f.router, "GET", path, nil, f.u)
			var page sectionData
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &page) != nil || page.Controls[field].Editable != (want == 200) {
				t.Fatalf("read %d %s", rr.Code, rr.Body)
			}
			if _, found := page.Fields[field]; found && (scenario == "blocked-view" || scenario == "new-field") {
				t.Fatalf("unexpected visible setting %s", field)
			}
			if scenario == "security" && !page.Controls["fsGroup"].Editable {
				t.Fatalf("missing selected control %+v", page.Controls)
			}
			body := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{field: value}}
			if rr := doWithUser(t, f.router, "PUT", path, body, f.u); rr.Code != want {
				t.Fatalf("write %d %s, want %d", rr.Code, rr.Body, want)
			}
		})
	}
}

func TestEnvWithoutConfigMasksUnknownOrMalformedAliases(t *testing.T) {
	for _, scenario := range []string{"known", "missing", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			f := aliasFixture(t)
			setEnvVars(f.src, []envKV{{Name: "CF_API_KEY", Value: "sensitive-env"}, {Name: "VISIBLE", Value: "ordinary"}})
			unstructured.RemoveNestedField(f.src.Object, "spec", "config")
			want := configRedactedMarker
			switch scenario {
			case "known":
				want = "ordinary"
			case "missing":
				if err := unstructured.SetNestedField(f.src.Object, "missing", "spec", "templateRef", "name"); err != nil {
					t.Fatal(err)
				}
			case "malformed":
				if err := unstructured.SetNestedField(f.tmpl.Object, "invalid", "spec", "configSchema"); err != nil {
					t.Fatal(err)
				}
				if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			newConfigRuleCache(f.k).redact(t.Context(), f.src)
			env, _, err := unstructured.NestedSlice(f.src.Object, "spec", "env")
			if err != nil || len(env) != 2 || env[0].(map[string]any)["value"] != configRedactedMarker || env[1].(map[string]any)["value"] != want {
				t.Fatalf("env %v, err %v", env, err)
			}
		})
	}
}
