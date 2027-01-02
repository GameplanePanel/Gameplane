package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

func contentTestPlacement(t *testing.T) (*access.Runtime, *auth.User, *kube.Client, *unstructured.Unstructured) {
	t.Helper()
	rt, user, k, gs := inlineTestPlacement(t, "servers:read", "servers:write", "backups:read", "backups:write")
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	tmpl.Object["spec"] = map[string]any{"image": "game", "capabilities": map[string]any{"mods": map[string]any{
		"path": "mods", "idList": map[string]any{"env": "MODS"},
		"install":  map[string]any{"allowedHosts": []any{"cdn"}},
		"registry": map[string]any{"providers": []any{map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "PACK"}}}},
	}}}
	if _, err = templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	return rt, user, k, gs
}

func blockContentAction(ctx context.Context, rt *access.Runtime, id int64, action string) error {
	const ns = scope.DefaultNamespace
	_, err := rt.Store.DB.ExecContext(ctx, `INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,server_name,server_uid,action,selectors)
 VALUES(?,?,'local','local-generation',?,?,'arena','server-uid',?,'[]')`, action, id, ns, "uid-"+ns, action)
	return err
}

type scopedManifest struct {
	calls  int
	old    bool
	change func(context.Context) error
}

func (f *scopedManifest) GetJSON(ctx context.Context, name, namespace, path string, out any) error {
	f.calls++
	bound, ok := rbac.BoundServerIdentity(ctx)
	if !ok || bound.UID != "server-uid" || name != "arena" || namespace != scope.DefaultNamespace || path != "/scoped/content/v1/mods" || f.old {
		return errors.New("unsupported manifest")
	}
	*out.(*[]installedMod) = []installedMod{managedMod("installed.jar", "modrinth", "project", "v0")}
	if f.change != nil {
		return f.change(ctx)
	}
	return nil
}

func TestScopedModUpdatesRejectOlderAgentsAndRecheckAfterManifest(t *testing.T) {
	rt, user, _, _ := contentTestPlacement(t)
	lister := &scopedManifest{old: true}
	provider := &fakeProvider{}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountModUpdatesWithRegistry(r, rt.Registry, fakeSet{p: provider}, lister)
	const route = "/servers/arena/mods/updates"
	if rr := doWithUser(t, r, "GET", route, nil, user); rr.Code != http.StatusBadGateway || lister.calls != 1 || provider.gotProject != "" {
		t.Fatalf("old agent %d %s", rr.Code, rr.Body)
	}
	lister.old = false
	if rr := doWithUser(t, r, "GET", route, nil, user); rr.Code != 200 || lister.calls != 2 || provider.gotProject != "project" {
		t.Fatalf("current agent %d %s", rr.Code, rr.Body)
	}
	provider.gotProject = ""
	lister.change = func(ctx context.Context) error { return blockContentAction(ctx, rt, user.ID, "content.browse") }
	if rr := doWithUser(t, r, "GET", route, nil, user); rr.Code != 403 || lister.calls != 3 || provider.gotProject != "" {
		t.Fatalf("lost permission %d %s", rr.Code, rr.Body)
	}
}

type changingCatalog struct {
	fakeProvider
	change func(context.Context) error
}

func (p *changingCatalog) Versions(ctx context.Context, project string, filter registry.Filter) ([]registry.Version, error) {
	if p.change != nil {
		if err := p.change(ctx); err != nil {
			return nil, err
		}
		p.change = nil
	}
	return p.fakeProvider.Versions(ctx, project, filter)
}

func TestPackCatalogDutyOnPreviewDirectAndFullSettings(t *testing.T) {
	for _, replace := range []bool{false, true} {
		for _, generic := range []bool{false, true} {
			for _, when := range []string{"before", "during", "never"} {
				mode := "install"
				if replace {
					mode = "replace"
				}
				route := "direct"
				if generic {
					route = "generic"
				}
				t.Run(mode+"/"+route+"/"+when, func(t *testing.T) {
					rt, user, k, gs := contentTestPlacement(t)
					const base = "/servers/arena"
					action := "content.packInstall"
					if replace {
						action = "content.packReplace"
						previous := map[string]any{"provider": "modrinth", "project": "previous", "version": "v0"}
						_ = unstructured.SetNestedMap(gs.Object, previous, "spec", "modpack")
						_ = unstructured.SetNestedMap(gs.Object, previous, "status", "modpack", "applied")
						if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
							t.Fatal(err)
						}
					}
					provider := &changingCatalog{}
					set := fakeSet{p: provider}
					r := chi.NewRouter()
					r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
					MountRegistryWithRegistry(r, rt.Registry, set)
					MountResourcesWithContent(r, rt.Registry, rt.Store, nil, set, "control")
					MountServerSettingsWithContent(r, rt.Registry, nil, set, RegistryOptions{})
					block := func(ctx context.Context) error { return blockContentAction(ctx, rt, user.ID, "content.browse") }
					if when == "before" {
						if err := block(t.Context()); err != nil {
							t.Fatal(err)
						}
					}
					pack := map[string]any{"provider": "modrinth", "project": "approved", "version": "v1"}
					op := sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/modpack"}
					body := map[string]any{"expectedUid": "server-uid", "requests": []previewRequest{{Action: action, Operation: op, Value: pack}}}
					preview := doWithUser(t, r, "POST", base+"/access/preview", body, user)
					var decisions []access.Decision
					if preview.Code != 200 || json.Unmarshal(preview.Body.Bytes(), &decisions) != nil || len(decisions) != 1 || (decisions[0].Status == access.Permitted) != (when != "before") {
						t.Fatalf("preview %d %s", preview.Code, preview.Body)
					}
					if when == "during" {
						provider.change = block
					}
					method, path, input, want := "POST", base+"/modpack", any(pack), 202
					if generic {
						desired := gs.DeepCopy()
						_ = unstructured.SetNestedMap(desired.Object, pack, "spec", "modpack")
						method, path, input, want = "PUT", base, desired, 200
					}
					if when != "never" {
						want = 403
					}
					result := doWithUser(t, r, method, path, input, user)
					if result.Code != want {
						t.Fatalf("status %d want %d: %s", result.Code, want, result.Body)
					}
					got, err := k.GetServer(t.Context(), gs.GetNamespace(), gs.GetName())
					if err != nil {
						t.Fatal(err)
					}
					if (strAt(got, "spec", "modpack", "project") == "approved") != (when == "never") || when == "before" && provider.gotProject != "" {
						t.Fatalf("history or provider changed unexpectedly %#v %s", got.Object, provider.gotProject)
					}
				})
			}
		}
	}
}

// A pack install can be applying as the user edits the separate ID list.
// A transition after route admission, or between the GET and UPDATE, must
// preserve the operator's progress and every independently authorized input.
func TestScopedIDsDuringPackReconciliation(t *testing.T) {
	for _, change := range []string{"read", "write", "conflict", "spec", "pin", "owner", "pack", "applied", "different-applied", "different-target", "different-request", "no-selection"} {
		t.Run(change, func(t *testing.T) {
			rt, user, k, gs := contentTestPlacement(t)
			client := k.Dynamic.(*dynamicfake.FakeDynamicClient)
			res := kube.GVRs["servers"]
			_ = unstructured.SetNestedMap(gs.Object, map[string]any{"provider": "modrinth", "project": "pack", "version": "v1"}, "spec", "modpack")
			if change == "no-selection" {
				unstructured.RemoveNestedField(gs.Object, "spec", "modpack")
			}
			if err := client.Tracker().Update(res, gs, gs.GetNamespace()); err != nil {
				t.Fatal(err)
			}
			live := gs.DeepCopy()
			_ = unstructured.SetNestedField(live.Object, "Applying", "status", "modpack", "phase")
			switch change {
			case "spec":
				_ = unstructured.SetNestedField(live.Object, "other", "spec", "modpack", "project")
			case "applied", "different-applied", "different-target":
				selection, _, _ := unstructured.NestedMap(gs.Object, "spec", "modpack")
				if change != "applied" {
					selection["version"] = "other"
				}
				key := "applied"
				if change == "different-target" {
					key = "target"
				}
				_ = unstructured.SetNestedMap(live.Object, selection, "status", "modpack", key)
			case "different-request":
				_ = unstructured.SetNestedField(live.Object, "other", "status", "modpack", "requestId")
			case "pin":
				live.SetAnnotations(map[string]string{access.RecoveryDestinationUID: ""})
			case "owner":
				live.SetAnnotations(map[string]string{ownerIDAnnotation: "99999"})
			}
			advance := func() {
				if err := client.Tracker().Update(res, live, live.GetNamespace()); err != nil {
					t.Fatal(err)
				}
			}
			updates := 0
			client.PrependReactor("update", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
				updates++
				if updates == 1 && change == "conflict" {
					advance()
					return true, nil, apierrors.NewConflict(res.GroupResource(), gs.GetName(), errors.New("pack status changed"))
				}
				return false, nil, nil
			})
			r := chi.NewRouter()
			r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if change != "conflict" {
						advance()
					}
					next.ServeHTTP(w, req)
				})
			})
			MountModIDsWithRegistry(r, rt.Registry)
			MountRegistryWithRegistry(r, rt.Registry, fakeSet{p: &fakeProvider{}})
			method, path, want, writes := "PUT", "/servers/arena/mods/ids", 403, 0
			switch change {
			case "read":
				method, want = "GET", 200
			case "write", "applied":
				want, writes = 200, 1
			case "conflict":
				want, writes = 200, 2
			case "pack":
				method, path = "DELETE", "/servers/arena/modpack"
			}
			rr := doWithUser(t, r, method, path, []ModID{{ID: "new"}}, user)
			if rr.Code != want || updates != writes {
				t.Fatalf("status %d, writes %d, body %s", rr.Code, updates, rr.Body)
			}
			got, err := k.GetServer(t.Context(), gs.GetNamespace(), gs.GetName())
			if err != nil || strAt(got, "status", "modpack", "phase") != "Applying" || (len(readModIDs(got)) == 1) != (writes > 0) {
				t.Fatalf("concurrent pack state lost: %v %v", got, err)
			}
		})
	}
}

func TestScopedIDWriteConflictRechecksEveryAction(t *testing.T) {
	rt, user, k, gs := contentTestPlacement(t)
	writeModIDs(gs, []ModID{{ID: "retained"}, {ID: "removed"}})
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("update", "gameservers", func(clienttesting.Action) (bool, runtime.Object, error) {
		calls++
		if calls == 1 {
			if err := blockContentAction(t.Context(), rt, user.ID, "content.remove"); err != nil {
				t.Fatal(err)
			}
			return true, nil, apierrors.NewConflict(kube.GVRs["servers"].GroupResource(), "arena", errors.New("status write"))
		}
		return false, nil, nil
	})
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountModIDsWithRegistry(r, rt.Registry)
	result := doWithUser(t, r, "PUT", "/servers/arena/mods/ids", []ModID{{ID: "retained", Name: "changed"}, {ID: "new"}}, user)
	if result.Code != 409 || calls != 1 {
		t.Fatalf("conflict status %d writes %d: %s", result.Code, calls, result.Body)
	}
}

func TestContentRejectsAmbiguousSelectionsBeforeRegistry(t *testing.T) {
	rt, user, _, _ := contentTestPlacement(t)
	set := &recordingRegistrySet{provider: &fakeProvider{}}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountRegistryWithRegistry(r, rt.Registry, set)
	MountModIDsWithRegistry(r, rt.Registry)
	for _, tc := range []struct{ method, suffix, body string }{
		{"PUT", "/mods/ids", `null`},
		{"PUT", "/mods/ids", `[{"id":"a","ID":"b"}]`},
		{"PUT", "/mods/ids", `[{"id":"a","project":"a"}]`},
		{"PUT", "/mods/ids", `[] []`},
		{"POST", "/modpack", `{"project":"a","ref":"b","version":"v1"}`},
		{"POST", "/modpack", `{"project":"..","version":"v1"}`},
		{"POST", "/modpack", `{"project":"a","version":"v1","backupFirst":true,"BackupFirst":false}`},
		{"POST", "/modpack", `{"project":"a","version":"v1"}` + strings.Repeat(" ", 4096)},
		{"POST", "/modpack?provider=other", `{"provider":"modrinth","project":"a","version":"v1"}`},
		{"DELETE", "/modpack?backupFirst=false&backupFirst=true", ""},
		{"GET", "/mods/registry/search?provider=modrinth&provider=other", ""},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), user), tc.method, "/servers/arena"+tc.suffix, strings.NewReader(tc.body))
		r.ServeHTTP(rec, req)
		if rec.Code != 400 || set.calls != 0 {
			t.Fatalf("%s %s: got %d registry calls %d %s", tc.method, tc.suffix, rec.Code, set.calls, rec.Body)
		}
	}
}

func TestModIDRevisionBindsPlacementUIDLabelsAndOrder(t *testing.T) {
	rt, user, k, gs := contentTestPlacement(t)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountModIDsWithRegistry(r, rt.Registry)
	const route = "/servers/arena/mods/ids"
	read := func() string {
		t.Helper()
		rec := doWithUser(t, r, "GET", route, nil, user)
		v := rec.Header().Get("ETag")
		if rec.Code != 200 || len(v) != 66 || v[0] != '"' || v[65] != '"' {
			t.Fatalf("read %d ETag %q %s", rec.Code, v, rec.Body)
		}
		return v
	}
	save := func(want int, matches ...string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), user), "PUT", route, strings.NewReader(`[{"id":"a","name":"A"},{"id":"b"}]`))
		for _, version := range matches {
			req.Header.Add("If-Match", version)
		}
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("save %d want %d %s", rec.Code, want, rec.Body)
		}
		return rec.Header().Get("ETag")
	}
	empty := read()
	updated := save(200, empty)
	if updated == empty || updated != read() || save(200, updated) != updated {
		t.Fatal("save did not return the current ordered list revision")
	}
	save(412, updated, updated)
	save(412, "*")
	save(412, empty)
	for _, tc := range []struct {
		ids     []ModID
		replace bool
	}{
		{[]ModID{{ID: "a", Name: "A2"}, {ID: "b"}}, false},
		{[]ModID{{ID: "b"}, {ID: "a", Name: "A"}}, false},
		{[]ModID{{ID: "a", Name: "A"}, {ID: "b"}}, true},
	} {
		writeModIDs(gs, tc.ids)
		if tc.replace {
			gs.SetUID("replacement")
		}
		if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		changed := read()
		save(412, updated)
		if changed == updated || changed != read() {
			t.Fatal("stale write changed the selected server")
		}
	}
}

func TestContentProviderAdmissionRejectsAmbiguousVersionsAndPackOnlyInstalls(t *testing.T) {
	rt, _, k, _ := contentTestPlacement(t)
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	file := registry.File{Filename: "approved.jar", DownloadURL: "https://cdn/approved.jar", Primary: true}
	version := registry.Version{ID: "v1", Files: []registry.File{file}}
	for _, tc := range []struct {
		name     string
		rows     []any
		versions []registry.Version
		allowed  bool
	}{
		{"ordinary", []any{map[string]any{"provider": "modrinth"}}, []registry.Version{version}, true},
		{"dependencies", []any{map[string]any{"provider": "modrinth", "modpacksOnly": true, "modpacks": map[string]any{}}}, []registry.Version{version}, true},
		{"environment packs", []any{map[string]any{"provider": "modrinth", "modpacksOnly": true, "modpacks": map[string]any{"refEnv": "PACK"}}}, []registry.Version{version}, false},
		{"missing pack mode", []any{map[string]any{"provider": "modrinth", "modpacksOnly": true}}, []registry.Version{version}, false},
		{"ambiguous provider", []any{map[string]any{"provider": "modrinth"}, map[string]any{"provider": "modrinth"}}, []registry.Version{version}, false},
		{"ambiguous version", []any{map[string]any{"provider": "modrinth"}}, []registry.Version{version, {ID: "v1"}}, false},
		{"ambiguous artifact", []any{map[string]any{"provider": "modrinth"}}, []registry.Version{{ID: "v1", Files: []registry.File{file, file}}}, false},
		{"undeclared host", []any{map[string]any{"provider": "modrinth"}}, []registry.Version{{ID: "v1", Files: []registry.File{{Filename: "file.jar", DownloadURL: "https://other.invalid/file.jar"}}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := unstructured.SetNestedSlice(tmpl.Object, tc.rows, "spec", "capabilities", "mods", "registry", "providers"); err != nil {
				t.Fatal(err)
			}
			if _, err := templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			s, err := rt.Resolve(t.Context(), "local", scope.DefaultNamespace, "arena")
			if err != nil {
				t.Fatal(err)
			}
			reg := &fakeVersionsProvider{byProject: map[string][]registry.Version{"project": tc.versions}}
			f, err := ContentResolver(fakeSet{p: reg})(t.Context(), s, "modrinth", "project", "v1", "")
			if (err == nil) != tc.allowed || tc.allowed && f.URL != file.DownloadURL {
				t.Fatalf("file %#v err %v", f, err)
			}
			if reg.calls.Load() > 0 && (tc.name == "environment packs" || tc.name == "ambiguous provider" || tc.name == "missing pack mode") {
				t.Fatal("contacted an unapproved provider")
			}
		})
	}
}

func TestPackPreviewRejectsInvalidSelectionsBeforeProvider(t *testing.T) {
	rt, user, _, _ := contentTestPlacement(t)
	set := &recordingRegistrySet{provider: &fakeProvider{}}
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountServerSettingsWithContent(r, rt.Registry, nil, set, RegistryOptions{})
	var requests []previewRequest
	for _, value := range []map[string]any{
		{"project": "bad project", "version": "v1"},
		{"project": "..", "version": "v1"},
		{"project": "approved", "version": "v1", "ref": "other"},
		{"project": "approved", "version": "v1", "hidden": true},
		{"project": "approved"},
	} {
		requests = append(requests, previewRequest{Action: "content.packInstall", Operation: sa.Operation{Transport: "HTTP", Name: "POST /servers/{name}/modpack"}, Value: value})
	}
	rr := doWithUser(t, r, "POST", "/servers/arena/access/preview", map[string]any{"requests": requests}, user)
	var decisions []access.Decision
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &decisions) != nil || len(decisions) != len(requests) || set.calls != 0 {
		t.Fatalf("preview %d %s calls %d", rr.Code, rr.Body, set.calls)
	}
	for _, d := range decisions {
		if d.Status == access.Permitted {
			t.Fatal("invalid selection admitted")
		}
	}
}

type modpackReadFunc func(context.Context, string, string, string, string, int64) ([]byte, error)

func (fn modpackReadFunc) ReadFileForCluster(ctx context.Context, cl, server, ns, path string, limit int64) ([]byte, error) {
	return fn(ctx, cl, server, ns, path, limit)
}

func TestModpackStatusDropsDetailsAfterLosingFullRead(t *testing.T) {
	rt, user, k, gs := contentTestPlacement(t)
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	providers := []any{map[string]any{"provider": "modrinth", "modpacks": map[string]any{"refEnv": "PACK", "missingFilesPath": "missing.txt"}}}
	_ = unstructured.SetNestedSlice(tmpl.Object, providers, "spec", "capabilities", "mods", "registry", "providers")
	if _, err := templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = unstructured.SetNestedMap(gs.Object, map[string]any{"provider": "modrinth", "project": "project", "version": "v1"}, "spec", "modpack")
	gs.Object["status"] = map[string]any{"phase": "Running", "modpack": map[string]any{"message": "private status"}}
	if _, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(gs.GetNamespace()).Update(t.Context(), gs, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := 0
	files := modpackReadFunc(func(ctx context.Context, cl, server, ns, path string, _ int64) ([]byte, error) {
		calls++
		if cl != "local" || server != "arena" || ns != gs.GetNamespace() || path != "missing.txt" {
			t.Errorf("wrong target %s %s %s %s", cl, server, ns, path)
		}
		if err := blockContentAction(ctx, rt, user.ID, "files.read"); err != nil {
			t.Error(err)
		}
		return []byte("private mod   private.jar   https://www.curseforge.com/f"), nil
	})
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountRegistryWithOptions(r, rt.Registry, fakeSet{p: &fakeProvider{}}, RegistryOptions{Files: files})
	for _, want := range []int{403, 200} {
		rec := doWithUser(t, r, http.MethodGet, "/servers/arena/modpack", nil, user)
		if rec.Code != want || strings.Contains(rec.Body.String(), "private") || calls != 1 {
			t.Fatalf("status %d calls %d %s", rec.Code, calls, rec.Body)
		}
	}
}

// Registries that never publish a loader or game version must not block installs on loader-declaring servers.
func TestCatalogInstallChecksOnlyPublishedDimensions(t *testing.T) {
	rt, _, k, _ := contentTestPlacement(t)
	templates := k.Dynamic.Resource(kube.GVRs["templates"])
	tmpl, err := templates.Get(t.Context(), "game", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	file := registry.File{Filename: "approved.jar", DownloadURL: "https://cdn/approved.jar", Primary: true}
	for _, tc := range []struct {
		name     string
		provider string
		loader   string
		version  registry.Version
		allowed  bool
	}{
		{"thunderstore resolves on a loader server", "thunderstore", "bepinex", registry.Version{ID: "v1", Files: []registry.File{file}}, true},
		{"hangar paper plugin on paper", "hangar", "paper", registry.Version{ID: "v1", Loaders: []string{"paper"}, Files: []registry.File{file}}, true},
		{"hangar paper plugin refused on forge", "hangar", "forge", registry.Version{ID: "v1", Loaders: []string{"paper"}, Files: []registry.File{file}}, false},
		{"modrinth version without loaders refused", "modrinth", "bepinex", registry.Version{ID: "v1", Files: []registry.File{file}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := unstructured.SetNestedSlice(tmpl.Object, []any{map[string]any{"provider": tc.provider}}, "spec", "capabilities", "mods", "registry", "providers"); err != nil {
				t.Fatal(err)
			}
			if err := unstructured.SetNestedSlice(tmpl.Object, []any{map[string]any{"id": "v1", "default": true, "loader": tc.loader}}, "spec", "versions"); err != nil {
				t.Fatal(err)
			}
			if _, err := templates.Update(t.Context(), tmpl, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			s, err := rt.Resolve(t.Context(), "local", scope.DefaultNamespace, "arena")
			if err != nil {
				t.Fatal(err)
			}
			reg := &fakeVersionsProvider{byProject: map[string][]registry.Version{"project": {tc.version}}}
			f, err := ContentResolver(fakeSet{p: reg})(t.Context(), s, tc.provider, "project", "v1", "")
			if (err == nil) != tc.allowed || tc.allowed && f.URL != file.DownloadURL {
				t.Fatalf("file %#v err %v", f, err)
			}
		})
	}
}
