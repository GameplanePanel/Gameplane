package handlers

import (
	"net/http"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func followingFixture() *notesFixture {
	f := newNotesFixture()
	unstructured.RemoveNestedField(f.module.Object, "spec", "version")
	_ = unstructured.SetNestedMap(f.module.Object, map[string]any{
		"version": "2.1.0", "reason": "ImportantNotes", "importantVersions": []any{"2.0.0"},
	}, "status", "heldUpdate")
	return f
}

func TestModuleUpdate_ConfirmKeepsFollowing(t *testing.T) {
	store := newTestStore(t)
	r, k := followingFixture().router(t, store)
	const path = "/modules/arena/update"
	win := decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, path, nil, testAdminUser()), 200)
	if !win.Follows || !win.Held || !win.RequiresConfirmation {
		t.Fatalf("window: %+v", win)
	}

	stale := map[string]any{"confirm": map[string]any{"version": "2.0.0", "notesFingerprint": win.NotesFingerprint}}
	if refusal := decodeBody[moduleUpdateRefusal](t, doWithUser(t, r, http.MethodPost, path, stale, testAdminUser()), http.StatusConflict); refusal.Code != codeModuleNotesChanged {
		t.Errorf("stale confirmation: %+v", refusal)
	}

	// The same notes say nothing about a version that nobody offers yet.
	future := map[string]any{"confirm": map[string]any{"version": "3.0.0", "notesFingerprint": win.NotesFingerprint}}
	if refusal := decodeBody[moduleUpdateRefusal](t, doWithUser(t, r, http.MethodPost, path, future, testAdminUser()), http.StatusConflict); refusal.Code != codeModuleNotesChanged {
		t.Errorf("version that is not offered: %+v", refusal)
	}
	if accepted := moduleSpec(t, k, "acceptedVersion"); accepted != "" {
		t.Fatalf("acceptedVersion=%q after refusals", accepted)
	}

	body := map[string]any{"confirm": map[string]any{"version": "2.1.0", "notesFingerprint": win.NotesFingerprint}}
	if rr := doWithUser(t, r, http.MethodPost, path, body, testAdminUser()); rr.Code != 200 {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	if accepted, version := moduleSpec(t, k, "acceptedVersion"), moduleSpec(t, k, "version"); accepted != "2.1.0" || version != "" {
		t.Errorf("acceptedVersion=%q version=%q", accepted, version)
	}
	var rows int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE target LIKE 'module.update_confirmed %'").Scan(&rows); err != nil || rows != 1 {
		t.Errorf("audit rows=%d err=%v", rows, err)
	}

	// The accepted version is settled, even while the operator still installs it.
	win = decodeBody[moduleUpdateWindow](t, doWithUser(t, r, http.MethodGet, path, nil, testAdminUser()), 200)
	if win.RequiresConfirmation {
		t.Errorf("asks again: %+v", win)
	}
}

func TestModuleUpdate_ConfirmInstalledVersion(t *testing.T) {
	f := followingFixture()
	_ = unstructured.SetNestedField(f.module.Object, "2.1.0", "status", "appliedVersion")
	r, k := f.router(t, nil)
	for _, version := range []string{"2.1.0", "2.0.0"} {
		body := map[string]any{"confirm": map[string]any{"version": version, "notesFingerprint": "sha256:x"}}
		refusal := decodeBody[moduleUpdateRefusal](t, doWithUser(t, r, http.MethodPost, "/modules/arena/update", body, testAdminUser()), http.StatusConflict)
		if refusal.Code != codeModuleUpToDate {
			t.Errorf("%s: %+v", version, refusal)
		}
	}
	if moduleSpec(t, k, "acceptedVersion") != "" {
		t.Error("an installed version was accepted")
	}
}

func TestModuleUpdate_FollowingModuleCanBePinned(t *testing.T) {
	r, k := followingFixture().router(t, nil)
	if rr := doWithUser(t, r, http.MethodPost, "/modules/arena/update", map[string]any{"version": "1.1.0"}, testAdminUser()); rr.Code != 200 {
		t.Fatalf("status: %d %s", rr.Code, rr.Body)
	}
	if got := moduleSpec(t, k, "version"); got != "1.1.0" {
		t.Errorf("version: %s", got)
	}
}
