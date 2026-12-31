package handlers

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

const installedNotesText = `apiVersion: gameplane.local/module-changelog/v1
releases:
  - version: 1.0.0
    notes: As it was installed.
`

func TestInstalledModuleHistory(t *testing.T) {
	f := newNotesFixture()
	f.installed = storedNotes(modulenotes.InstalledName("arena"), "sha256:old", installedNotesText, "GameTemplate", f.template)
	r, k := f.router(t, nil)
	read := func() moduleHistory {
		return decodeBody[moduleHistory](t, doWithUser(t, r, http.MethodGet, "/modules/arena/changelog", nil, testAdminUser()), 200)
	}
	if got := read(); got.Version != "1.0.0" || len(got.Releases) != 1 || got.Releases[0].Notes != "As it was installed." {
		t.Errorf("history: %+v", got)
	}

	// It does not need the source.
	if err := k.Dynamic.Resource(kube.GVRModuleSource).Delete(t.Context(), "official", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.ChangelogState != modulenotes.StateAvailable || len(got.Releases) != 1 {
		t.Errorf("history without the source: %+v", got)
	}
}

func TestInstalledModuleHistory_FallsBackToOfferedNotes(t *testing.T) {
	f := newNotesFixture()
	// Stored for another bundle, for example before an update by hand.
	f.installed = storedNotes(modulenotes.InstalledName("arena"), "sha256:other", installedNotesText, "GameTemplate", f.template)
	r, _ := f.router(t, nil)
	got := decodeBody[moduleHistory](t, doWithUser(t, r, http.MethodGet, "/modules/arena/changelog", nil, testAdminUser()), 200)
	// Nothing above the installed version is part of its history.
	if !slices.Equal(releaseVersions(got.Releases), []string{"1.0.0"}) || got.Releases[0].Notes != "First release." {
		t.Errorf("history: %+v", got)
	}
}

func TestInstalledModuleHistory_NothingInstalledYet(t *testing.T) {
	f := newNotesFixture()
	unstructured.RemoveNestedField(f.module.Object, "status", "appliedVersion")
	r, _ := f.router(t, nil)
	got := decodeBody[moduleHistory](t, doWithUser(t, r, http.MethodGet, "/modules/arena/changelog", nil, testAdminUser()), 200)
	if got.Version != "" || len(got.Releases) != 0 {
		t.Errorf("history: %+v", got)
	}
}

func TestInstalledModuleHistory_NoFile(t *testing.T) {
	f := newNotesFixture()
	f.row["changelogState"], f.offered = "None", nil
	r, _ := f.router(t, nil)
	rr := doWithUser(t, r, http.MethodGet, "/modules/arena/changelog", nil, testAdminUser())
	got := decodeBody[moduleHistory](t, rr, 200)
	if got.ChangelogState != modulenotes.StateNone || !strings.Contains(rr.Body.String(), `"releases":[]`) {
		t.Errorf("history: %s", rr.Body)
	}
}

func TestOfferedModuleHistory(t *testing.T) {
	f := newNotesFixture()
	f.extra = []runtime.Object{newSource("beta", []any{map[string]any{"name": "arena", "latestVersion": "3.0.0", "versions": []any{"3.0.0"}, "changelogState": "None"}})}
	r, _ := f.router(t, nil)
	const path = "/modules/catalog/arena/changelog"
	got := decodeBody[moduleHistory](t, doWithUser(t, r, http.MethodGet, path+"?source=official", nil, testAdminUser()), 200)
	if got.Version != "2.1.0" || !slices.Equal(releaseVersions(got.Releases), []string{"2.1.0", "2.0.0", "1.1.0", "1.0.0"}) {
		t.Errorf("history: %+v", got)
	}
	if rr := doWithUser(t, r, http.MethodGet, path, nil, testAdminUser()); rr.Code != http.StatusBadRequest {
		t.Errorf("two sources, none named: %d %s", rr.Code, rr.Body)
	}
	for _, missing := range []string{path + "?source=nobody", "/modules/catalog/unknown/changelog"} {
		if rr := doWithUser(t, r, http.MethodGet, missing, nil, testAdminUser()); rr.Code != http.StatusNotFound {
			t.Errorf("%s: %d", missing, rr.Code)
		}
	}

	only, _ := newNotesFixture().router(t, nil)
	if rr := doWithUser(t, only, http.MethodGet, path, nil, testAdminUser()); rr.Code != 200 {
		t.Errorf("one source, none named: %d %s", rr.Code, rr.Body)
	}
}
