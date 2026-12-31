package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

const (
	notesNamespace = "gameplane-system"
	notesText      = `apiVersion: gameplane.local/module-changelog/v1
releases:
  - version: 2.1.0
    notes: Faster start.
  - version: 2.0.0
    date: "2026-12-25"
    important: true
    notes: Copy the world first.
  - version: 1.1.0
    notes: Small fixes.
  - version: 1.0.0
    notes: First release.
`
)

// notesFixture is one source that offers arena 2.1.0, and the module installed
// at 1.0.0 with a fixed version.
type notesFixture struct {
	row       map[string]any
	module    *unstructured.Unstructured
	template  *unstructured.Unstructured
	offered   *corev1.ConfigMap
	installed *corev1.ConfigMap
	extra     []runtime.Object
}

func ownerReference(kind string, owner metav1.Object) []metav1.OwnerReference {
	yes := true
	return []metav1.OwnerReference{{APIVersion: "gameplane.local/v1alpha1", Kind: kind, Name: owner.GetName(), UID: owner.GetUID(), Controller: &yes}}
}

func storedNotes(name, digest, text, kind string, owner metav1.Object) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: notesNamespace, UID: types.UID("uid-" + name), ResourceVersion: "1", OwnerReferences: ownerReference(kind, owner),
			Annotations: map[string]string{modulenotes.AnnotationSource: "official", modulenotes.AnnotationModule: "arena", modulenotes.AnnotationDigest: digest},
		},
		Data: map[string]string{modulenotes.FileName: text},
	}
}

func newNotesFixture() *notesFixture {
	f := &notesFixture{
		row: map[string]any{
			"name": "arena", "digest": "sha256:new", "latestVersion": "2.1.0", "versions": []any{"2.1.0", "2.0.0", "1.2.0", "1.1.0", "1.0.0"},
			"changelogState": "Available", "importantVersions": []any{"2.0.0"}, "homepage": "https://arena.example/",
		},
		module: newModuleWithStatus("arena",
			map[string]any{"source": map[string]any{"name": "official"}, "name": "arena", "version": "1.0.0"},
			map[string]any{"appliedVersion": "1.0.0", "appliedDigest": "sha256:old", "appliedTemplate": "arena"}),
	}
	f.template = templateObj("arena", nil)
	testObjectIdentity(f.template)
	f.template.SetOwnerReferences(ownerReference("Module", f.module))
	f.offered = storedNotes(modulenotes.OfferedName("official", "arena"), "sha256:new", notesText, "ModuleSource", newSource("official", nil))
	return f
}

func (f *notesFixture) client(t *testing.T) *kube.Client {
	t.Helper()
	objs := append([]runtime.Object{newSource("official", []any{f.row}), f.module, f.template}, f.extra...)
	k := fakeKubeClient(objs...)
	for _, cm := range []*corev1.ConfigMap{f.offered, f.installed} {
		if cm == nil {
			continue
		}
		if _, err := k.Typed.CoreV1().ConfigMaps(notesNamespace).Create(t.Context(), cm, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func (f *notesFixture) router(t *testing.T, store *db.Store) (http.Handler, *kube.Client) {
	t.Helper()
	k := f.client(t)
	reg := clusterTestRegistry(k)
	r := liveClusterTestRouter(t, reg, store)
	var opts []ModulesOption
	if store != nil {
		opts = append(opts, WithModuleAudit(audit.New(store)))
	}
	MountModulesWithRegistry(r, reg, notesNamespace, opts...)
	return r, k
}

func moduleUser(keys ...string) *auth.User {
	granted := map[string]struct{}{}
	for _, key := range keys {
		granted[key] = struct{}{}
	}
	return &auth.User{ID: 54, Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {"*": granted}}}
}

func decodeBody[T any](t *testing.T, rr *httptest.ResponseRecorder, code int) T {
	t.Helper()
	var out T
	if rr.Code != code {
		t.Fatalf("status=%d, want %d: %s", rr.Code, code, rr.Body)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v: %s", err, rr.Body)
	}
	return out
}

func releaseVersions(releases []modulenotes.Release) []string {
	out := []string{}
	for _, r := range releases {
		out = append(out, r.Version)
	}
	return out
}

func moduleSpec(t *testing.T, k *kube.Client, field string) string {
	t.Helper()
	mod, err := k.Dynamic.Resource(kube.GVRModule).Get(t.Context(), "arena", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return strAt(mod, "spec", field)
}

func TestModuleUpdateWindow(t *testing.T) {
	r, _ := newNotesFixture().router(t, nil)
	win := decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, testAdminUser()), 200)
	if win.InstalledVersion != "1.0.0" || win.TargetVersion != "2.1.0" || win.Source != "official" || win.Follows || win.Held {
		t.Errorf("window: %+v", win)
	}
	if got := releaseVersions(win.Releases); !slices.Equal(got, []string{"2.1.0", "2.0.0", "1.1.0"}) {
		t.Errorf("releases: %v", got)
	}
	if !slices.Equal(win.MissingVersions, []string{"1.2.0"}) {
		t.Errorf("missing: %v", win.MissingVersions)
	}
	if !win.RequiresConfirmation || win.ChangelogState != modulenotes.StateAvailable || win.Homepage != "https://arena.example/" {
		t.Errorf("window: %+v", win)
	}
	if win.NotesFingerprint != modulenotes.Fingerprint(win.Releases) {
		t.Errorf("fingerprint: %s", win.NotesFingerprint)
	}
}

func TestModuleUpdateWindow_States(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*notesFixture)
		state   modulenotes.State
		confirm bool
		refuses bool
	}{
		{"no notes", func(f *notesFixture) { f.row["changelogState"] = "None" }, modulenotes.StateNone, false, false},
		{"damaged", func(f *notesFixture) { f.row["changelogState"] = "Invalid" }, modulenotes.StateInvalid, true, true},
		{"not signed", func(f *notesFixture) { f.row["changelogState"] = "Unverified" }, modulenotes.StateUnverified, true, true},
		{"older operator", func(f *notesFixture) { delete(f.row, "changelogState") }, modulenotes.StateUnknown, true, false},
		{"text missing", func(f *notesFixture) { f.offered = nil }, modulenotes.StateInvalid, true, true},
		{"text of another bundle", func(f *notesFixture) { f.offered.Annotations[modulenotes.AnnotationDigest] = "sha256:other" }, modulenotes.StateInvalid, true, true},
		{"text without its owner", func(f *notesFixture) { f.offered.OwnerReferences = nil }, modulenotes.StateInvalid, true, true},
		{"nothing important", func(f *notesFixture) {
			f.offered.Data[modulenotes.FileName] = strings.Replace(notesText, "    important: true\n", "", 1)
		}, modulenotes.StateAvailable, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNotesFixture()
			tc.change(f)
			r, k := f.router(t, nil)
			win := decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, testAdminUser()), 200)
			if win.ChangelogState != tc.state || win.RequiresConfirmation != tc.confirm {
				t.Errorf("state=%q confirm=%v", win.ChangelogState, win.RequiresConfirmation)
			}
			rr := doWithUser(t, r, http.MethodPost, "/modules/arena/update", map[string]any{"version": "2.1.0"}, testAdminUser())
			if !tc.refuses {
				if rr.Code != 200 || moduleSpec(t, k, "version") != "2.1.0" {
					t.Fatalf("update refused: %d %s", rr.Code, rr.Body)
				}
				return
			}
			refusal := decodeBody[moduleUpdateRefusal](t, rr, http.StatusConflict)
			if refusal.Code != codeModuleConfirmationRequired || refusal.Update == nil || moduleSpec(t, k, "version") != "1.0.0" {
				t.Errorf("refusal: %+v", refusal)
			}
		})
	}
}

func TestModuleUpdateWindow_UnsafeHomepageIsLeftOut(t *testing.T) {
	for _, page := range []string{"http://arena.example/", "javascript:alert(1)", "https://user:secret@arena.example/", "https:///x"} {
		f := newNotesFixture()
		f.row["homepage"] = page
		r, _ := f.router(t, nil)
		rr := doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, testAdminUser())
		if rr.Code != 200 || strings.Contains(rr.Body.String(), "homepage") {
			t.Errorf("%s: %d %s", page, rr.Code, rr.Body)
		}
	}
}

func TestModuleUpdateWindow_NothingNewer(t *testing.T) {
	f := newNotesFixture()
	_ = unstructured.SetNestedField(f.module.Object, "2.1.0", "status", "appliedVersion")
	r, _ := f.router(t, nil)
	refusal := decodeBody[moduleUpdateRefusal](t, doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, testAdminUser()), http.StatusConflict)
	if refusal.Code != codeModuleUpToDate {
		t.Errorf("refusal: %+v", refusal)
	}
	if rr := doWithUser(t, r, http.MethodGet, "/modules/missing/update", nil, testAdminUser()); rr.Code != http.StatusNotFound {
		t.Errorf("unknown module: %d", rr.Code)
	}
}

func arenaServer(namespace, name, phase, policy string) *unstructured.Unstructured {
	gs := fleetObject("GameServer", namespace, name, "uid-"+name)
	gs.SetResourceVersion("1")
	gs.Object["spec"] = map[string]any{"templateRef": map[string]any{"name": "arena"}}
	if policy != "" {
		gs.Object["spec"].(map[string]any)["templateRollout"] = map[string]any{"policy": policy}
	}
	gs.Object["status"] = map[string]any{"phase": phase}
	return gs
}

func TestModuleUpdateWindow_Servers(t *testing.T) {
	f := newNotesFixture()
	other := arenaServer(scope.DefaultNamespace, "other", "Running", "")
	_ = unstructured.SetNestedField(other.Object, "minecraft", "spec", "templateRef", "name")
	f.extra = []runtime.Object{
		arenaServer(scope.DefaultNamespace, "a-runs", "Running", ""),
		arenaServer(scope.DefaultNamespace, "b-stopped", "Stopped", ""),
		arenaServer(scope.DefaultNamespace, "c-asleep", "Suspended", "Automatic"),
		arenaServer(scope.DefaultNamespace, "d-asks", "Running", "OnRequest"),
		other,
	}
	r, _ := f.router(t, nil)
	win := decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, testAdminUser()), 200)
	got := map[string]string{}
	for _, server := range win.Servers.Items {
		got[server.Name] = server.Effect
	}
	want := map[string]string{"a-runs": effectRestarts, "b-stopped": effectNextStart, "c-asleep": effectNextStart, "d-asks": effectWaits}
	if len(got) != len(want) || win.Servers.Hidden != 0 {
		t.Fatalf("servers: %+v", win.Servers)
	}
	for name, effect := range want {
		if got[name] != effect {
			t.Errorf("%s: %q, want %q", name, got[name], effect)
		}
	}

	// A reader of modules without any right on servers learns only the number.
	rr := doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, moduleUser("modules:read"))
	win = decodeBody[moduleUpdateWindow](t, rr, 200)
	if len(win.Servers.Items) != 0 || win.Servers.Hidden != 4 || strings.Contains(rr.Body.String(), "a-runs") {
		t.Errorf("hidden servers: %s", rr.Body)
	}
}

func TestModuleUpdate_Confirmation(t *testing.T) {
	store := newTestStore(t)
	r, k := newNotesFixture().router(t, store)
	const path = "/modules/arena/update"
	win := decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, path, nil, testAdminUser()), 200)

	for name, confirm := range map[string]map[string]any{
		"other notes":   {"version": "2.1.0", "notesFingerprint": "sha256:other"},
		"other version": {"version": "2.0.0", "notesFingerprint": win.NotesFingerprint},
	} {
		refusal := decodeBody[moduleUpdateRefusal](t, doWithUser(t, r, http.MethodPost, path, map[string]any{"version": "2.1.0", "confirm": confirm}, testAdminUser()), http.StatusConflict)
		if refusal.Code != codeModuleNotesChanged || refusal.Update == nil || refusal.Update.NotesFingerprint != win.NotesFingerprint {
			t.Errorf("%s: %+v", name, refusal)
		}
	}
	if moduleSpec(t, k, "version") != "1.0.0" {
		t.Fatal("a refused update changed the module")
	}

	body := map[string]any{"version": "2.1.0", "confirm": map[string]any{"version": "2.1.0", "notesFingerprint": win.NotesFingerprint}}
	if rr := doWithUser(t, r, http.MethodPost, path, body, testAdminUser()); rr.Code != 200 {
		t.Fatalf("confirmed update: %d %s", rr.Code, rr.Body)
	}
	if got := moduleSpec(t, k, "version"); got != "2.1.0" {
		t.Errorf("version: %s", got)
	}
	want := "module.update_confirmed module=arena source=official from=1.0.0 to=2.1.0 notes=" + win.NotesFingerprint
	var rows int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE target=?", want).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("audit rows=%d err=%v", rows, err)
	}
}

func TestModuleUpdate_NoAuditNoUpdate(t *testing.T) {
	r, k := newNotesFixture().router(t, nil)
	win := decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, "/modules/arena/update", nil, testAdminUser()), 200)
	body := map[string]any{"version": "2.1.0", "confirm": map[string]any{"version": "2.1.0", "notesFingerprint": win.NotesFingerprint}}
	if rr := doWithUser(t, r, http.MethodPost, "/modules/arena/update", body, testAdminUser()); rr.Code != http.StatusInternalServerError {
		t.Errorf("status: %d %s", rr.Code, rr.Body)
	}
	if got := moduleSpec(t, k, "version"); got != "1.0.0" {
		t.Errorf("the module changed to %s without an audit entry", got)
	}
}

func TestModuleUpdate_FreeMoves(t *testing.T) {
	for _, tc := range []struct{ name, applied, target string }{
		{"before the important note", "1.0.0", "1.1.0"},
		{"after the important note", "2.0.0", "2.1.0"},
		{"to an older version", "2.1.0", "1.0.0"},
		{"to the installed version", "2.1.0", "2.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNotesFixture()
			_ = unstructured.SetNestedField(f.module.Object, tc.applied, "status", "appliedVersion")
			r, k := f.router(t, nil)
			if rr := doWithUser(t, r, http.MethodPost, "/modules/arena/update", map[string]any{"version": tc.target}, testAdminUser()); rr.Code != 200 {
				t.Fatalf("status: %d %s", rr.Code, rr.Body)
			}
			if got := moduleSpec(t, k, "version"); got != tc.target {
				t.Errorf("version: %s", got)
			}
		})
	}
}

func TestModuleUpdate_BadRequests(t *testing.T) {
	r, _ := newNotesFixture().router(t, nil)
	for _, body := range []map[string]any{
		{},
		{"confirm": map[string]any{"version": "2.1.0"}},
		{"version": "2.1.0", "confirm": map[string]any{"notesFingerprint": "sha256:x"}},
		// This module has a fixed version, so there is nothing to follow.
		{"confirm": map[string]any{"version": "2.1.0", "notesFingerprint": "sha256:x"}},
		{"version": "2.1.0", "force": true},
	} {
		if rr := doWithUser(t, r, http.MethodPost, "/modules/arena/update", body, testAdminUser()); rr.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s", body, rr.Code, rr.Body)
		}
	}
}

// PATCH is part of API v1: a script that updates modules keeps working.
func TestModulePatch_NeverRefusesBecauseOfNotes(t *testing.T) {
	for _, state := range []string{"Available", "Invalid", "Unverified", "None", ""} {
		f := newNotesFixture()
		f.row["changelogState"] = state
		r, k := f.router(t, nil)
		rr := doWithUser(t, r, http.MethodPatch, "/modules/arena", map[string]any{"version": "2.1.0"}, testAdminUser())
		out := decodeBody[struct {
			Spec           map[string]any        `json:"spec"`
			ImportantNotes []modulenotes.Release `json:"importantNotes"`
		}](t, rr, 200)
		if out.Spec["version"] != "2.1.0" || moduleSpec(t, k, "version") != "2.1.0" {
			t.Errorf("%q: %s", state, rr.Body)
		}
		var want []string
		if state == "Available" {
			want = []string{"2.0.0"}
		}
		if got := releaseVersions(out.ImportantNotes); !slices.Equal(got, want) {
			t.Errorf("%q: important notes %v, want %v", state, got, want)
		}
	}
}

func TestModuleChangelogRights(t *testing.T) {
	r, k := newNotesFixture().router(t, nil)
	reader := moduleUser("modules:installed:read", "modules:catalog:read")
	installedOnly := moduleUser("modules:installed:read")
	for _, tc := range []struct {
		name, method, path string
		user               *auth.User
		want               int
	}{
		{"window with both views", http.MethodGet, "/modules/arena/update", reader, 200},
		{"window without the catalog", http.MethodGet, "/modules/arena/update", installedOnly, 403},
		{"history of an installed module", http.MethodGet, "/modules/arena/changelog", installedOnly, 200},
		{"history of an offered module", http.MethodGet, "/modules/catalog/arena/changelog", installedOnly, 403},
		{"offered module with the catalog", http.MethodGet, "/modules/catalog/arena/changelog", moduleUser("modules:catalog:read"), 200},
		{"no right on modules", http.MethodGet, "/modules/arena/changelog", moduleUser("servers:read"), 403},
		{"update without the right", http.MethodPost, "/modules/arena/update", reader, 403},
		{"update with the right", http.MethodPost, "/modules/arena/update", moduleUser("modules:installed:read", "modules:catalog:read", "modules:upgrade"), 200},
	} {
		var body any
		if tc.method == http.MethodPost {
			body = map[string]any{"version": "1.1.0"}
		}
		if rr := doWithUser(t, r, tc.method, tc.path, body, tc.user); rr.Code != tc.want {
			t.Errorf("%s: %d, want %d: %s", tc.name, rr.Code, tc.want, rr.Body)
		}
	}
	if got := moduleSpec(t, k, "version"); got != "1.1.0" {
		t.Errorf("version: %s", got)
	}
}

func TestModuleCatalog_OneRowForEachCopy(t *testing.T) {
	f := newNotesFixture()
	second := newModuleWithStatus("arena-beta",
		map[string]any{"source": map[string]any{"name": "beta"}, "name": "arena"},
		map[string]any{"appliedVersion": "2.9.0", "heldUpdate": map[string]any{"version": "3.0.0", "reason": "ImportantNotes"}})
	f.extra = []runtime.Object{second, newSource("beta", []any{map[string]any{
		"name": "arena", "latestVersion": "3.0.0", "versions": []any{"3.0.0", "2.9.0"}, "changelogState": "None",
	}})}
	r, _ := f.router(t, nil)
	out := decodeBody[catalogResponse](t, doWithUser(t, r, http.MethodGet, "/modules/catalog", nil, testAdminUser()), 200)
	if len(out.Items) != 2 {
		t.Fatalf("rows: %+v", out.Items)
	}
	first, copied := out.Items[0], out.Items[1]
	// 3.0.0 is the newest of all sources, but not of the source of this copy.
	if first.ModuleName != "arena" || first.UpdateVersion != "2.1.0" || !first.UpdateImportant || first.HeldUpdate != nil || first.ChangelogState != "Available" {
		t.Errorf("first copy: %+v", first)
	}
	if copied.ModuleName != "arena-beta" || copied.InstalledVersion != "2.9.0" || copied.UpdateVersion != "3.0.0" || copied.UpdateImportant ||
		copied.HeldUpdate["version"] != "3.0.0" || copied.ChangelogState != "None" || len(copied.Sources) != 2 {
		t.Errorf("second copy: %+v", copied)
	}
	if len(first.Sources) != 2 || first.PinnedVersion != "1.0.0" || copied.PinnedVersion != "" {
		t.Errorf("rows mixed up: %+v", out.Items)
	}

	// Without the right to see installed modules, one plain row is left.
	out = decodeBody[catalogResponse](t, doWithUser(t, r, http.MethodGet, "/modules/catalog", nil, moduleUser("modules:catalog:read")), 200)
	if len(out.Items) != 1 || out.Items[0].Installed || out.Items[0].UpdateVersion != "" || out.Items[0].HeldUpdate != nil {
		t.Errorf("catalog only: %+v", out.Items)
	}
}
