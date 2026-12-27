package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type initialContentFixture struct {
	rt        *access.Runtime
	u         *auth.User
	k         *kube.Client
	src, tmpl *unstructured.Unstructured
	catalog   *placementCatalog
	router    chi.Router
}

type placementCatalog struct {
	fakeVersionsProvider
	onLookup func(context.Context) error
}

func (p *placementCatalog) Versions(ctx context.Context, project string, filter registry.Filter) ([]registry.Version, error) {
	if p.onLookup != nil {
		if err := p.onLookup(ctx); err != nil {
			return nil, err
		}
		p.onLookup = nil
	}
	return p.fakeVersionsProvider.Versions(ctx, project, filter)
}

func newInitialContentFixture(t *testing.T) *initialContentFixture {
	t.Helper()
	rt, u, k, src := inlineTestPlacement(t, "servers:read", "servers:write", "templates:read", "backups:read", "backups:restore", "backups:write")
	u.Username = "inline-actor"
	tmpl := modpackTestTemplate("game")
	tmpl.SetUID("template-uid")
	tmpl.SetGeneration(1)
	_ = unstructured.SetNestedMap(tmpl.Object, map[string]any{
		"neoforge": map[string]any{"path": "mods"},
		"forge":    map[string]any{"path": "mods"},
	}, "spec", "capabilities", "mods", "loaders")
	_ = unstructured.SetNestedMap(tmpl.Object, map[string]any{"env": "MODS"}, "spec", "capabilities", "mods", "idList")
	if _, err := k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	src.Object["spec"].(map[string]any)["modpack"] = map[string]any{"provider": "modrinth", "project": "approved", "version": "v1"}
	writeModIDs(src, []ModID{{ID: "42", Name: "Installed"}})
	p := &placementCatalog{}
	p.byProject = map[string][]registry.Version{"approved": {{ID: "v1", Loaders: []string{"NeoForge"}, GameVersions: []string{"1.21.1"}}}}
	set := fakeSet{p: p}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountLifecycleWithContent(r, rt.Registry, nil, set, "control")
	MountResourcesWithContent(r, rt.Registry, rt.Store, nil, set, "control")
	MountServerSettingsWithContent(r, rt.Registry, nil, set, RegistryOptions{})
	return &initialContentFixture{rt, u, k, src, tmpl, p, r}
}

func (f *initialContentFixture) block(ctx context.Context, action string) error {
	const ns = scope.DefaultNamespace
	_, err := f.rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
	VALUES('blocked-copy',?,'local','local-generation',?,?,'copy','replaced-copy',?,'[]')`, f.u.ID, ns, "uid-"+ns, action)
	return err
}

func (f *initialContentFixture) persistSource(t *testing.T) {
	t.Helper()
	if _, err := f.k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(f.src.GetNamespace()).Update(t.Context(), f.src, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
}

func (f *initialContentFixture) create(t *testing.T, ok bool) {
	t.Helper()
	obj := fleetObject("GameServer", scope.DefaultNamespace, "copy", "")
	obj.SetAnnotations(f.src.GetAnnotations())
	obj.Object["spec"] = f.src.Object["spec"]
	rr := doWithUser(t, f.router, "POST", "/servers", obj, f.u)
	want := http.StatusCreated
	if !ok {
		want = http.StatusForbidden
	}
	if rr.Code != want {
		t.Fatalf("create %d %s want %d", rr.Code, rr.Body, want)
	}
	f.requireCopy(t, ok)
}

func (f *initialContentFixture) requireCopy(t *testing.T, ok bool) {
	t.Helper()
	obj, err := f.k.GetServer(t.Context(), scope.DefaultNamespace, "copy")
	if !ok {
		if !apierrors.IsNotFound(err) {
			t.Fatalf("wrote refused copy: %v %v", obj, err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, has, _ := unstructured.NestedMap(f.src.Object, "spec", "modpack"); has {
		id := strAt(obj, "spec", "modpack", "requestId")
		backup, _, _ := unstructured.NestedBool(obj.Object, "spec", "modpack", "backupFirst")
		if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(id) || id == strings.Repeat("e", 32) || backup || obj.GetAnnotations()[packDestinationUID] != "" || obj.GetAnnotations()[modpackAdoptedAnnotation] != "" {
			t.Fatalf("unapproved request controls %v", obj.Object)
		}
	}
	if ids := readModIDs(obj); len(ids) != 1 || ids[0].ID != "42" || ids[0].Name != "Installed" {
		t.Fatalf("IDs %v", ids)
	}
	if env, _, _ := unstructured.NestedSlice(obj.Object, "spec", "env"); len(env) > 0 && (len(env) != 1 || env[0].(map[string]any)["name"] != "ORDINARY") {
		t.Fatalf("copied content override %v", env)
	}
}

func TestInitialContentChecksEveryDutyAtFuturePlacement(t *testing.T) {
	for _, action := range []string{"content.install", "content.packInstall", "content.view", "content.browse", "power.restart", "allow", "manual-ids", "during-provider"} {
		t.Run(action, func(t *testing.T) {
			f := newInitialContentFixture(t)
			switch action {
			case "allow":
			case "manual-ids":
				unstructured.RemoveNestedField(f.src.Object, "spec", "modpack")
				unstructured.RemoveNestedField(f.tmpl.Object, "spec", "capabilities", "mods", "registry")
				if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			case "during-provider":
				f.catalog.onLookup = func(ctx context.Context) error { return f.block(ctx, "content.install") }
			default:
				if err := f.block(t.Context(), action); err != nil {
					t.Fatal(err)
				}
			}
			f.create(t, action == "allow" || action == "manual-ids")
			if calls := f.catalog.calls.Load(); (calls > 0) != (action == "allow" || action == "during-provider") {
				t.Fatalf("unexpected catalog lookups before approval %d", calls)
			}
		})
	}
}

func TestInitialContentRejectsInvalidSelectionAndForgedPins(t *testing.T) {
	for _, bad := range []string{"loader", "game", "duplicate", "missing", "unknown", "unstable", "request", "backup", "bad-id", "duplicate-id", "malformed-ids", "env-pack", "env-ids",
		packDestinationUID, packDestinationName, modpackRemoveAnnotation, modpackAdoptedAnnotation, "gameplane.local/access-mod-ids", "gameplane.local/access-modpack-request-id"} {
		t.Run(bad, func(t *testing.T) {
			f := newInitialContentFixture(t)
			pack := f.src.Object["spec"].(map[string]any)["modpack"].(map[string]any)
			versions := f.catalog.byProject["approved"]
			switch bad {
			case "loader":
				versions[0].Loaders = []string{"forge"}
			case "game":
				versions[0].GameVersions = []string{"1.12.2"}
			case "duplicate":
				f.catalog.byProject["approved"] = append(versions, versions[0])
			case "missing":
				pack["version"] = "v2"
			case "unknown":
				pack["provider"] = "other"
			case "unstable":
				delete(pack, "version")
			case "request":
				pack["requestId"] = strings.Repeat("a", 32)
			case "backup":
				pack["backupFirst"] = true
			case "bad-id":
				writeModIDs(f.src, []ModID{{ID: "bad;unsafe"}})
			case "duplicate-id":
				writeModIDs(f.src, []ModID{{ID: "one"}, {ID: "one"}})
			case "malformed-ids":
				_ = unstructured.SetNestedSlice(f.src.Object, []any{map[string]any{"id": "one", "label": "shadow"}}, "spec", "mods", "ids")
			case "env-pack":
				setEnvVars(f.src, []envKV{{Name: "MODRINTH_MODPACK", Value: "other"}})
			case "env-ids":
				setEnvVars(f.src, []envKV{{Name: "MODS", Value: "52"}})
			default:
				f.src.SetAnnotations(map[string]string{bad: "set"})
			}
			f.create(t, false)
		})
	}
}

func TestCloneAndCSICheckInitialContentIndependently(t *testing.T) {
	for _, mode := range []string{"allowed", "blocked-ids", "blocked-pack", "wrong-loader", "legacy-env", "append-override", "source-modified"} {
		t.Run(mode, func(t *testing.T) {
			f := newInitialContentFixture(t)
			f.src.SetAnnotations(map[string]string{packDestinationUID: "other", packDestinationName: "approved", modpackAdoptedAnnotation: "true"})
			pack := f.src.Object["spec"].(map[string]any)["modpack"].(map[string]any)
			pack["backupFirst"] = true
			pack["requestId"] = strings.Repeat("e", 32)
			setEnvVars(f.src, []envKV{{Name: "ORDINARY", Value: "keep"}, {Name: "MODRINTH_MODPACK", Value: "other"}, {Name: "TYPE", Value: "stale"}, {Name: "MODS", Value: "99"}})
			switch mode {
			case "blocked-ids":
				if err := f.block(t.Context(), "content.install"); err != nil {
					t.Fatal(err)
				}
			case "blocked-pack":
				if err := f.block(t.Context(), "content.packInstall"); err != nil {
					t.Fatal(err)
				}
			case "wrong-loader":
				f.catalog.byProject["approved"][0].Loaders = []string{"other"}
			case "legacy-env":
				unstructured.RemoveNestedField(f.src.Object, "spec", "modpack")
			case "append-override":
				_ = unstructured.SetNestedField(f.tmpl.Object, "append", "spec", "capabilities", "mods", "idList", "mode")
				if _, err := f.k.Dynamic.Resource(kube.GVRs["templates"]).Update(t.Context(), f.tmpl, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			f.persistSource(t)
			f.requireCSI(t, mode)
			if mode == "source-modified" {
				return
			}
			allowed := mode == "allowed"
			rr := doWithUser(t, f.router, http.MethodGet, "/servers/arena/access/clone?newName=copy", nil, f.u)
			var result struct {
				Permitted bool `json:"permitted"`
			}
			if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &result) != nil || result.Permitted != allowed {
				t.Fatalf("clone preview %d %s", rr.Code, rr.Body)
			}
			rr = doWithUser(t, f.router, http.MethodPost, "/servers/arena:clone", map[string]any{"newName": "copy"}, f.u)
			if allowed && rr.Code != 200 || !allowed && rr.Code != 403 {
				t.Fatalf("clone %d %s", rr.Code, rr.Body)
			}
			f.requireCopy(t, allowed)
		})
	}
}

func (f *initialContentFixture) requireCSI(t *testing.T, mode string) {
	t.Helper()
	backup := admissionBackup(t, f.k, f.src, "volume-snapshot")
	ns := f.src.GetNamespace()
	job := fleetObject("Restore", ns, "recover", "")
	job.SetAnnotations(map[string]string{"gameplane.local/access-modpack-request-id": "forged", "gameplane.local/access-mod-ids": "forged"})
	job.Object["spec"] = map[string]any{"serverRef": map[string]any{"name": "copy"}, "backupRef": map[string]any{"name": backup.GetName()}}
	item := previewRequest{Action: "restores.createNew", Operation: recoveryOp("POST", "/restores"), Resource: &previewResource{Name: backup.GetName(), UID: string(backup.GetUID())}, Value: job.Object}
	rec := doWithUser(t, f.router, http.MethodPost, "/servers/arena/access/preview", map[string]any{"requests": []previewRequest{item}}, f.u)
	var out []access.Decision
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out) != 1 || (out[0].Status == access.Permitted) != (mode == "allowed" || mode == "source-modified") {
		t.Fatalf("CSI preview %d %s", rec.Code, rec.Body)
	}
	if mode == "source-modified" {
		f.catalog.onLookup = func(ctx context.Context) error {
			return blockContentAction(ctx, f.rt, f.u.ID, "content.view")
		}
	}
	rec = doWithUser(t, f.router, http.MethodPost, "/restores", job, f.u)
	got, err := f.k.Dynamic.Resource(kube.GVRs["restores"]).Namespace(ns).Get(t.Context(), job.GetName(), metav1.GetOptions{})
	if mode != "allowed" {
		if rec.Code != 403 || !apierrors.IsNotFound(err) {
			t.Fatalf("unauthorized restore %v %v %d %s", got, err, rec.Code, rec.Body)
		}
		return
	}
	if err != nil || rec.Code != 201 || strings.Contains(rec.Body.String(), "access-mod") {
		t.Fatalf("restore %v %d %s", err, rec.Code, rec.Body)
	}
	id := got.GetAnnotations()["gameplane.local/access-modpack-request-id"]
	if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(id) || id == strings.Repeat("e", 32) || got.GetAnnotations()["gameplane.local/access-mod-ids"] != "approved" {
		t.Fatalf("CSI controls %v", got.GetAnnotations())
	}
}
