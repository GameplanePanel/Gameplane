package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestInitialContentRejectsChangedAliasesAndTemplateDuringLookup(t *testing.T) {
	f := newInitialContentFixture(t)
	setEnvVars(f.src, []envKV{{Name: "ORDINARY", Value: "other"}})
	f.catalog.onLookup = func(ctx context.Context) error {
		tmpl := f.tmpl.DeepCopy()
		_ = unstructured.SetNestedField(tmpl.Object, "ORDINARY", "spec", "capabilities", "mods", "idList", "env")
		_, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(ctx, tmpl, metav1.UpdateOptions{})
		return err
	}
	f.create(t, false)
	if f.catalog.onLookup != nil {
		t.Fatal("test did not reach the registry")
	}
}

func TestContentOverrideRefusalExplainsMigration(t *testing.T) {
	f := newInitialContentFixture(t)
	f.setContentSchema(t, false)
	_ = unstructured.SetNestedField(f.src.Object, "old-list", "spec", "config", "LAUNCH")
	f.persistSource(t)
	respond := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Accept", "application/problem+json")
		f.router.ServeHTTP(w, r)
	})
	for path, body := range map[string]any{
		"/servers/arena:clone": map[string]any{"newName": "copy"},
		"/servers":             map[string]any{"metadata": map[string]any{"name": "copy"}, "spec": f.src.Object["spec"]},
	} {
		rr := doWithUser(t, respond, "POST", path, body, f.u)
		if rr.Code != 403 || !strings.Contains(rr.Body.String(), "server.content.legacy_override") || !strings.Contains(rr.Body.String(), "Kubernetes administrator") || strings.Contains(rr.Body.String(), "old-list") {
			t.Fatalf("legacy content at %s returned %d %s", path, rr.Code, rr.Body)
		}
	}
	f.requireCopy(t, false)
}

func TestPackKeyCheckUsesEffectiveImage(t *testing.T) {
	tmpl := modpackTestTemplate("game")
	server := serverWithVersion(scope.DefaultNamespace, "arena", "game", "1.21.1-neoforge")
	target := &modTarget{server: server, template: tmpl, cluster: "remote"}
	provider, ok := pickProvider(tmpl, "curseforge")
	if !ok {
		t.Fatal("missing provider")
	}
	h := &registryHandler{}
	if got := h.modpacksBlockedReason(t.Context(), target, provider); got != "" {
		t.Fatalf("ordinary image %s", got)
	}
	_ = unstructured.SetNestedField(server.Object, "server:java8", "spec", "image")
	if got := h.modpacksBlockedReason(t.Context(), target, provider); got != blockedCurseForgeKeyNotShared {
		t.Fatal("ignored server image override")
	}
	unstructured.RemoveNestedField(server.Object, "spec", "image")
	_ = unstructured.SetNestedField(tmpl.Object, "server:java8", "spec", "image")
	if got := h.blockedReasonFor(t.Context(), target, provider, nil); got != blockedCurseForgeKeyNotShared {
		t.Fatal("ignored template fallback image")
	}
}

func TestNewContentRequiresSeparateWorkloadAuthority(t *testing.T) {
	f := newInitialContentFixture(t)
	store := f.rt.Store
	seedRole(t, store, "new-servers", "servers:create", "templates:read")
	f.u = &auth.User{ID: seedUser(t, store, "new-user", "new-servers", "")}
	bindAccountActor(t, store, f.u, "new-servers")
	f.create(t, false)
	if f.catalog.calls.Load() != 0 {
		t.Fatal("unverified placement contacted registry")
	}
	const ns = scope.DefaultNamespace
	seedRole(t, store, "manage-content")
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid)
		VALUES(?,'manage-content','local',?,'workload','local-generation',?)`, f.u.ID, ns, "uid-"+ns); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "INSERT INTO workload_role_inheritance(role_name,server_role_id) VALUES('manage-content','administrator')"); err != nil {
		t.Fatal(err)
	}
	f.create(t, true)
}

func TestCSIChecksPinnedContentPolicyEvenWithTemplateRead(t *testing.T) {
	f := newInitialContentFixture(t)
	previous := f.tmpl.DeepCopy()
	_ = unstructured.SetNestedField(previous.Object, "OLD_MODS", "spec", "capabilities", "mods", "idList", "env")
	cm := pinRedactionTemplate(t, f.k, f.src, previous)
	cm.Data["access-template-uid"] = string(f.tmpl.GetUID())
	if _, err := f.k.Typed.CoreV1().ConfigMaps(cm.Namespace).Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.persistSource(t)
	f.requireCSI(t, "old-policy")
	if f.catalog.calls.Load() != 0 {
		t.Fatal("provider consulted before matching the pinned worker policy")
	}
	// A clone uses the current template, without copying the old revision.
	rr := doWithUser(t, f.router, "POST", "/servers/arena:clone", map[string]any{"newName": "copy"}, f.u)
	if rr.Code != 200 {
		t.Fatalf("clone %d %s", rr.Code, rr.Body)
	}
	f.requireCopy(t, true)
}

func (f *initialContentFixture) setContentSchema(t *testing.T, appendMode bool) {
	t.Helper()
	fields := []any{
		map[string]any{"name": "LAUNCH", "envName": "MODS", "type": "string", "default": ""},
		map[string]any{"name": "PACK", "envName": "MODRINTH_MODPACK", "type": "string", "default": ""},
		map[string]any{"name": "CHANNEL", "target": "file", "type": "string"},
	}
	if err := unstructured.SetNestedSlice(f.tmpl.Object, fields, "spec", "configSchema"); err != nil {
		t.Fatal(err)
	}
	if appendMode {
		_ = unstructured.SetNestedMap(f.tmpl.Object, map[string]any{"env": "MODS", "mode": "append", "format": " -mods={{ids}}"}, "spec", "capabilities", "mods", "idList")
	}
	if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestNewContentChecksConfigAliasesOnPlacement(t *testing.T) {
	for _, tc := range []struct {
		name, field, value string
		allow              bool
	}{
		{"default", "LAUNCH", "", true},
		{"ordinary", "CHANNEL", "custom", true},
		{"append", "LAUNCH", "Map?listen -MaxPlayers=17", true},
		{"append-override", "LAUNCH", "Map?listen -MoDs=123", false},
		{"pack-override", "PACK", "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newInitialContentFixture(t)
			f.setContentSchema(t, true)
			_ = unstructured.SetNestedField(f.src.Object, tc.value, "spec", "config", tc.field)
			f.create(t, tc.allow)
		})
	}
}

func TestExistingContentAliasesCannotBypassDedicatedActions(t *testing.T) {
	f := newInitialContentFixture(t)
	f.setContentSchema(t, true)
	unstructured.RemoveNestedField(f.src.Object, "spec", "modpack")
	unstructured.RemoveNestedField(f.src.Object, "spec", "mods")
	f.persistSource(t)
	for _, section := range []string{"game", "environment"} {
		path := "/servers/arena/settings/" + section
		action := "settings." + section + ".edit"
		fields := sectionData{UID: "server-uid", ResourceVersion: "37", Fields: map[string]any{"LAUNCH": "Map?listen -MaxPlayers=7"}}
		if rr := doWithUser(t, f.router, "PUT", path, fields, f.u); rr.Code != 200 {
			t.Fatalf("legitimate %s launch arguments %d %s", section, rr.Code, rr.Body)
		}
		for field, value := range map[string]string{"LAUNCH": "Map?listen -mods=123", "PACK": "other"} {
			item := previewRequest{Action: action, Selector: sa.Selector{Field: field}, Operation: sa.Operation{Transport: "HTTP", Name: "PUT /servers/{name}/settings/" + section}, Value: value}
			rr := doWithUser(t, f.router, http.MethodPost, "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{item}}, f.u)
			var out []access.Decision
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &out) != nil || len(out) != 1 || out[0].Status == access.Permitted {
				t.Fatalf("alias preview %d %s", rr.Code, rr.Body)
			}
			fields.Fields = map[string]any{field: value}
			if rr := doWithUser(t, f.router, "PUT", path, fields, f.u); rr.Code != 403 {
				t.Fatalf("%s alias %d %s", section, rr.Code, rr.Body)
			}
		}
	}
	for _, alias := range []string{"TYPE", "CF_SLUG", "CF_FILE_ID", "CF_API_KEY", "MODS"} {
		next := f.src.DeepCopy()
		setEnvVars(next, []envKV{{Name: alias, Value: "other"}})
		rr := doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u)
		if rr.Code != 403 {
			t.Fatalf("raw %s alias %d %s", alias, rr.Code, rr.Body)
		}
	}
}

func TestLegacyContentRemovalRequiresActionAndNoReactivation(t *testing.T) {
	for _, condition := range []string{"allowed", "blocked", "structured", "unrelated", "version", "replacement", "pack-blocked"} {
		t.Run(condition, func(t *testing.T) {
			f := newInitialContentFixture(t)
			f.setContentSchema(t, false)
			unstructured.RemoveNestedField(f.src.Object, "spec", "modpack")
			if condition != "structured" {
				unstructured.RemoveNestedField(f.src.Object, "spec", "mods")
			}
			key, action := "LAUNCH", "content.remove"
			if condition == "pack-blocked" {
				key, action = "PACK", "content.packRemove"
			}
			_ = unstructured.SetNestedField(f.src.Object, "legacy", "spec", "config", key)
			f.persistSource(t)
			next := f.src.DeepCopy()
			unstructured.RemoveNestedField(next.Object, "spec", "config", key)
			switch condition {
			case "blocked", "pack-blocked":
				if err := blockContentAction(t.Context(), f.rt, f.u.ID, action); err != nil {
					t.Fatal(err)
				}
			case "unrelated":
				next = f.src.DeepCopy()
				next.SetLabels(map[string]string{"group": "next"})
			case "version":
				next = f.src.DeepCopy()
				_ = unstructured.SetNestedField(next.Object, "1.12.2-forge", "spec", "version")
			case "replacement":
				_ = unstructured.SetNestedField(next.Object, "other", "spec", "config", key)
			}
			rr := doWithUser(t, f.router, "PUT", "/servers/arena", next, f.u)
			want := 403
			if condition == "allowed" || condition == "unrelated" {
				want = 200
			}
			if rr.Code != want {
				t.Fatalf("save %d %s, want %d", rr.Code, rr.Body, want)
			}
			got, err := f.k.GetServer(t.Context(), f.src.GetNamespace(), "arena")
			if err != nil || (strAt(got, "spec", "config", key) == "legacy") != (condition != "allowed") {
				t.Fatalf("unexpected retained field %v %v", got, err)
			}
		})
	}
}
