package controller

import (
	"context"
	"errors"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/GameplanePanel/gameplane/modulenotes"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
	"github.com/GameplanePanel/gameplane/operator/internal/verify"
)

const offeredNotes = "apiVersion: gameplane.local/module-changelog/v1\nreleases:\n  - {version: 2.0.0, important: true, notes: x}\n"

// signatures is a Verifier that rejects the listed references.
type signatures struct{ bad map[string]bool }

func (s signatures) Verify(_ context.Context, ref, _ string) error {
	if s.bad[ref] {
		return errors.New("no signature")
	}
	return nil
}

func notesSource() *gameplanev1alpha1.ModuleSource {
	return &gameplanev1alpha1.ModuleSource{ObjectMeta: metav1.ObjectMeta{Name: "official", UID: "source-uid"}}
}

func offeredEntry(digest string) []gameplanev1alpha1.ModuleEntry {
	return []gameplanev1alpha1.ModuleEntry{{Name: "mc", Reference: "r/mc", LatestVersion: "2.0.0", Versions: []string{"2.0.0"}, Digest: digest}}
}

func notesReconciler(t *testing.T, funcs interceptor.Funcs, bad ...string) *ModuleSourceReconciler {
	t.Helper()
	s := scrapeScheme(t)
	rejected := map[string]bool{}
	for _, ref := range bad {
		rejected[ref] = true
	}
	return &ModuleSourceReconciler{
		Client: fake.NewClientBuilder().WithScheme(s).WithInterceptorFuncs(funcs).Build(), Scheme: s, Namespace: "gp",
		NewVerifier: func(context.Context, *gameplanev1alpha1.ModuleSource) (verify.Verifier, error) {
			return signatures{bad: rejected}, nil
		},
	}
}

func storedNotes(t *testing.T, r *ModuleSourceReconciler) *corev1.ConfigMap {
	t.Helper()
	var cm corev1.ConfigMap
	err := r.Get(t.Context(), client.ObjectKey{Namespace: "gp", Name: modulenotes.OfferedName("official", "mc")}, &cm)
	if client.IgnoreNotFound(err) != nil {
		t.Fatal(err)
	}
	if err != nil {
		return nil
	}
	return &cm
}

func TestStoreChangelogs_UnchangedBundleWritesNothing(t *testing.T) {
	r := notesReconciler(t, interceptor.Funcs{})
	src := notesSource()
	first := offeredEntry("sha256:a")
	if r.storeChangelogs(t.Context(), src, nil, nil, first, map[string][]byte{"mc": []byte(offeredNotes)}, false) {
		t.Fatal("asked for a retry")
	}
	if first[0].ChangelogState != "Available" || len(first[0].ImportantVersions) != 1 {
		t.Fatalf("entry = %+v", first[0])
	}
	before := storedNotes(t, r)
	if before == nil {
		t.Fatal("no stored notes")
	}

	// Different text under the same digest would show a second write.
	again := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), src, nil, first, again, map[string][]byte{"mc": []byte("nonsense")}, true)
	if again[0].ChangelogState != "Available" || storedNotes(t, r).ResourceVersion != before.ResourceVersion {
		t.Errorf("entry = %+v; the stored notes were written again", again[0])
	}

	// A changed source spec, or a lost ConfigMap, starts over.
	if err := r.Delete(t.Context(), before); err != nil {
		t.Fatal(err)
	}
	r.storeChangelogs(t.Context(), src, nil, first, again, map[string][]byte{"mc": []byte(offeredNotes)}, true)
	if storedNotes(t, r) == nil {
		t.Error("the lost notes were not stored again")
	}
}

func TestStoreChangelogs_FailedSignature(t *testing.T) {
	r := notesReconciler(t, interceptor.Funcs{}, "r/mc")
	src := notesSource()
	src.Spec.Verify = &gameplanev1alpha1.VerifySpec{Key: &corev1.LocalObjectReference{Name: "key"}}
	entries := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), src, nil, nil, entries, map[string][]byte{"mc": []byte(offeredNotes)}, false)
	if entries[0].ChangelogState != "Unverified" || entries[0].ImportantVersions != nil || storedNotes(t, r) != nil {
		t.Fatalf("entry = %+v, stored = %v", entries[0], storedNotes(t, r))
	}

	// The signature arrives later, for the same bundle.
	r.NewVerifier = func(context.Context, *gameplanev1alpha1.ModuleSource) (verify.Verifier, error) {
		return verify.Nop{}, nil
	}
	again := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), src, nil, entries, again, map[string][]byte{"mc": []byte(offeredNotes)}, true)
	if again[0].ChangelogState != "Available" {
		t.Errorf("state = %q after the signature arrived", again[0].ChangelogState)
	}

	r.NewVerifier = func(context.Context, *gameplanev1alpha1.ModuleSource) (verify.Verifier, error) {
		return nil, errors.New("no key")
	}
	broken := offeredEntry("sha256:b")
	r.storeChangelogs(t.Context(), src, nil, again, broken, map[string][]byte{"mc": []byte(offeredNotes)}, true)
	if broken[0].ChangelogState != "Unverified" || storedNotes(t, r) != nil {
		t.Errorf("state = %q with a broken policy", broken[0].ChangelogState)
	}
}

func TestStoreChangelogs_FailedWriteIsRetried(t *testing.T) {
	r := notesReconciler(t, interceptor.Funcs{Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
		return errors.New("quota")
	}})
	entries := offeredEntry("sha256:a")
	if !r.storeChangelogs(t.Context(), notesSource(), nil, nil, entries, map[string][]byte{"mc": []byte(offeredNotes)}, false) {
		t.Error("no retry asked")
	}
	if entries[0].ChangelogState != "" {
		t.Errorf("state = %q, want none until the text is there", entries[0].ChangelogState)
	}
}

// Old notes that could not be removed are removed by the next index.
func TestStoreChangelogs_FailedRemovalIsRetried(t *testing.T) {
	broken := false
	r := notesReconciler(t, interceptor.Funcs{Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
		if broken {
			return errors.New("server is down")
		}
		return c.Delete(ctx, obj, opts...)
	}})
	first := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), notesSource(), nil, nil, first, map[string][]byte{"mc": []byte(offeredNotes)}, false)

	broken = true
	second := offeredEntry("sha256:b")
	if !r.storeChangelogs(t.Context(), notesSource(), nil, first, second, map[string][]byte{"mc": nil}, true) {
		t.Error("no retry asked")
	}
	// Damaged notes still need a confirmation while the old ones are in the way.
	damaged := offeredEntry("sha256:c")
	if !r.storeChangelogs(t.Context(), notesSource(), nil, first, damaged, map[string][]byte{"mc": []byte("releases: {")}, true) || damaged[0].ChangelogState != "Invalid" {
		t.Errorf("state = %q with damaged notes, want Invalid and a retry", damaged[0].ChangelogState)
	}
	broken = false
	third := offeredEntry("sha256:b")
	r.storeChangelogs(t.Context(), notesSource(), nil, second, third, map[string][]byte{"mc": nil}, true)
	if third[0].ChangelogState != "None" || storedNotes(t, r) != nil {
		t.Errorf("state = %q, stored = %v", third[0].ChangelogState, storedNotes(t, r))
	}
}

// A ConfigMap that was in the way can be gone, with the same bundle.
func TestStoreChangelogs_UnusableNotesAreReadAgain(t *testing.T) {
	r := notesReconciler(t, interceptor.Funcs{})
	foreign := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: "gp", Name: modulenotes.OfferedName("official", "mc")}}
	if err := r.Create(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}
	texts := map[string][]byte{"mc": []byte(offeredNotes)}
	first := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), notesSource(), nil, nil, first, texts, false)
	if first[0].ChangelogState != "Invalid" {
		t.Fatalf("state = %q with a foreign ConfigMap", first[0].ChangelogState)
	}
	if err := r.Delete(t.Context(), foreign); err != nil {
		t.Fatal(err)
	}
	again := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), notesSource(), nil, first, again, texts, true)
	if again[0].ChangelogState != "Available" {
		t.Errorf("state = %q after the ConfigMap was removed", again[0].ChangelogState)
	}
}

func TestCatalogIsCurrent(t *testing.T) {
	src := notesSource()
	src.Generation, src.Status.ObservedGeneration = 2, 2
	if catalogIsCurrent(src) {
		t.Error("a source that was never indexed counts as current")
	}
	for _, tc := range []struct {
		status     metav1.ConditionStatus
		generation int64
		want       bool
	}{{metav1.ConditionTrue, 2, true}, {metav1.ConditionTrue, 1, false}, {metav1.ConditionFalse, 2, false}} {
		src.Status.Conditions = []metav1.Condition{{Type: gameplanev1alpha1.ModuleSourceConditionSynced, Status: tc.status, ObservedGeneration: tc.generation}}
		if got := catalogIsCurrent(src); got != tc.want {
			t.Errorf("synced %s at generation %d: current = %v", tc.status, tc.generation, got)
		}
	}
}

func TestStoreChangelogs_FallsBackToPull(t *testing.T) {
	r := notesReconciler(t, interceptor.Funcs{})
	bundle := &modsrc.Bundle{Digest: "sha256:a", Changelog: []byte(offeredNotes)}
	entries := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), notesSource(), settleFetcher{bundle: bundle}, nil, entries, nil, false)
	if entries[0].ChangelogState != "Available" {
		t.Errorf("state = %q", entries[0].ChangelogState)
	}
	// The source changed between the index and the download.
	moved := offeredEntry("sha256:older")
	r.storeChangelogs(t.Context(), notesSource(), settleFetcher{bundle: bundle}, nil, moved, nil, false)
	if moved[0].ChangelogState != "" {
		t.Errorf("state = %q for a bundle that changed", moved[0].ChangelogState)
	}
}

// A module that could not be read this time keeps its notes.
func TestStoreChangelogs_KeepsNotesOfUnreadModule(t *testing.T) {
	r := notesReconciler(t, interceptor.Funcs{})
	entries := offeredEntry("sha256:a")
	r.storeChangelogs(t.Context(), notesSource(), nil, nil, entries, map[string][]byte{"mc": []byte(offeredNotes)}, false)
	stub := []gameplanev1alpha1.ModuleEntry{{Name: "mc", Reference: "r/mc"}}
	r.storeChangelogs(t.Context(), notesSource(), nil, entries, stub, nil, true)
	if storedNotes(t, r) == nil {
		t.Error("the notes were removed")
	}
	r.storeChangelogs(t.Context(), notesSource(), nil, stub, nil, nil, true)
	if storedNotes(t, r) != nil {
		t.Error("the notes of a removed module stayed")
	}
}
