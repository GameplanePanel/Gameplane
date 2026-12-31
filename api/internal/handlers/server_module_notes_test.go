package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

const serverNotesPath = "/servers/duel/module-notes"

func serverNotesRouter(t *testing.T, f *notesFixture, runs, seen string) (http.Handler, *kube.Client) {
	t.Helper()
	gs := arenaServer(scope.DefaultNamespace, "duel", "Running", "")
	annotations := map[string]string{}
	if runs != "" {
		annotations[annotationServerModuleVersion] = runs
	}
	if seen != "" {
		annotations[annotationServerNotesSeen] = seen
	}
	gs.SetAnnotations(annotations)
	f.extra = append(f.extra, gs, arenaServer(scope.DefaultNamespace, "neighbour", "Running", ""))
	k := f.client(t)
	reg := clusterTestRegistry(k)
	r := liveClusterTestRouter(t, reg, nil)
	MountResources(r, reg, nil)
	MountServerModuleNotes(r, reg, notesNamespace)
	return r, k
}

func serverUser(keys ...string) *auth.User {
	granted := map[string]struct{}{}
	for _, key := range keys {
		granted[key] = struct{}{}
	}
	return &auth.User{ID: 55, Perms: map[string]map[string]map[string]struct{}{scope.DefaultCluster: {scope.DefaultNamespace: granted}}}
}

func TestServerModuleNotes(t *testing.T) {
	for _, tc := range []struct {
		name, applied, runs, seen string
		change                    func(*notesFixture)
		done, ahead               []string
		unreadable                bool
	}{
		{name: "offered, not installed", applied: "1.0.0", runs: "1.0.0", seen: "1.0.0", ahead: []string{"2.0.0"}},
		{name: "installed, server waits", applied: "2.1.0", runs: "1.0.0", seen: "1.0.0", ahead: []string{"2.0.0"}},
		{name: "server runs it", applied: "2.1.0", runs: "2.1.0", seen: "1.0.0", done: []string{"2.0.0"}},
		{name: "module went back, server waits", applied: "1.0.0", runs: "2.1.0", seen: "1.0.0", done: []string{"2.0.0"}, change: func(f *notesFixture) {
			f.installed = storedNotes(modulenotes.InstalledName("arena"), "sha256:old", installedNotesText, "GameTemplate", f.template)
		}},
		{name: "module and source went back", applied: "2.1.0", runs: "2.2.0", seen: "1.0.0", done: []string{"2.0.0"}, change: func(f *notesFixture) {
			f.row["latestVersion"], f.row["versions"] = "1.0.0", []any{"1.0.0"}
			f.offered = storedNotes(modulenotes.OfferedName("official", "arena"), "sha256:new", installedNotesText, "ModuleSource", newSource("official", nil))
			f.installed = storedNotes(modulenotes.InstalledName("arena"), "sha256:old", notesText, "GameTemplate", f.template)
		}},
		{name: "dismissed", applied: "2.1.0", runs: "2.1.0", seen: "2.1.0"},
		{name: "past the important note", applied: "2.0.0", runs: "2.0.0", seen: "2.0.0"},
		{name: "nothing recorded yet", applied: "1.0.0"},
		{name: "not from a module", applied: "1.0.0", runs: "1.0.0", seen: "1.0.0", change: func(f *notesFixture) { f.template.SetOwnerReferences(nil) }},
		{name: "damaged notes ahead", applied: "1.0.0", runs: "1.0.0", seen: "1.0.0", change: func(f *notesFixture) { f.row["changelogState"] = "Invalid" }, unreadable: true},
		{name: "damaged notes that do not matter", applied: "2.1.0", runs: "2.1.0", seen: "2.1.0", change: func(f *notesFixture) { f.row["changelogState"] = "Invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newNotesFixture()
			_ = unstructured.SetNestedField(f.module.Object, tc.applied, "status", "appliedVersion")
			if tc.change != nil {
				tc.change(f)
			}
			r, _ := serverNotesRouter(t, f, tc.runs, tc.seen)
			// The right to see this one server is enough.
			rr := doWithUser(t, r, http.MethodGet, serverNotesPath, nil, serverUser("servers:read"))
			got := decodeBody[serverModuleNotes](t, rr, 200)
			if !slices.Equal(releaseVersions(got.Done), tc.done) || !slices.Equal(releaseVersions(got.Ahead), tc.ahead) || got.NotesUnreadable != tc.unreadable {
				t.Errorf("notice: %s", rr.Body)
			}
			for _, private := range []string{"official", "neighbour"} {
				if strings.Contains(rr.Body.String(), private) {
					t.Errorf("the notice names %q: %s", private, rr.Body)
				}
			}
		})
	}
}

func TestServerModuleNotes_Rights(t *testing.T) {
	r, k := serverNotesRouter(t, newNotesFixture(), "1.0.0", "1.0.0")
	if rr := doWithUser(t, r, http.MethodGet, serverNotesPath, nil, serverUser("backups:read")); rr.Code != http.StatusNotFound {
		t.Errorf("read without a right: %d %s", rr.Code, rr.Body)
	}
	if rr := doWithUser(t, r, http.MethodPost, serverNotesPath+"/dismiss", map[string]any{"version": "1.0.0"}, serverUser("servers:read")); rr.Code != http.StatusForbidden {
		t.Errorf("a reader dismissed the notice: %d %s", rr.Code, rr.Body)
	}
	if got := serverAnnotation(t, k, annotationServerNotesSeen); got != "1.0.0" {
		t.Errorf("seen: %s", got)
	}
}

func serverAnnotation(t *testing.T, k *kube.Client, key string) string {
	t.Helper()
	gs, err := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(scope.DefaultNamespace).Get(t.Context(), "duel", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return gs.GetAnnotations()[key]
}

func TestServerModuleNotes_Dismiss(t *testing.T) {
	f := newNotesFixture()
	_ = unstructured.SetNestedField(f.module.Object, "2.1.0", "status", "appliedVersion")
	r, k := serverNotesRouter(t, f, "2.1.0", "1.0.0")
	writer := serverUser("servers:read", "servers:write")
	dismiss := func(version string) int {
		return doWithUser(t, r, http.MethodPost, serverNotesPath+"/dismiss", map[string]any{"version": version}, writer).Code
	}
	if got := dismiss("2.0.0"); got != http.StatusConflict {
		t.Errorf("another version: %d", got)
	}
	if got := dismiss(""); got != http.StatusBadRequest {
		t.Errorf("no version: %d", got)
	}
	if got := serverAnnotation(t, k, annotationServerNotesSeen); got != "1.0.0" {
		t.Fatalf("seen after refusals: %s", got)
	}
	for range 2 {
		if got := dismiss("2.1.0"); got != http.StatusNoContent {
			t.Fatalf("dismiss: %d", got)
		}
	}
	if got := serverAnnotation(t, k, annotationServerNotesSeen); got != "2.1.0" {
		t.Errorf("seen: %s", got)
	}
	got := decodeBody[serverModuleNotes](t, doWithUser(t, r, http.MethodGet, serverNotesPath, nil, writer), 200)
	if len(got.Done) != 0 {
		t.Errorf("still shown: %+v", got)
	}
}

// Both annotations belong to the operator and the dismiss route.
func TestServerModuleNotes_AnnotationsAreProtected(t *testing.T) {
	live := arenaServer(scope.DefaultNamespace, "duel", "Running", "")
	live.SetAnnotations(map[string]string{annotationServerModuleVersion: "1.0.0", annotationServerNotesSeen: "1.0.0"})
	edited := live.DeepCopy()
	edited.SetAnnotations(map[string]string{annotationServerModuleVersion: "9.0.0"})
	protectServerAnnotations(edited, live)
	if got := edited.GetAnnotations(); got[annotationServerModuleVersion] != "1.0.0" || got[annotationServerNotesSeen] != "1.0.0" {
		t.Errorf("annotations: %v", got)
	}
}
