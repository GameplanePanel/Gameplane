//go:build envtest

package controller

import (
	"context"
	"fmt"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	"github.com/GameplanePanel/gameplane/modulenotes"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
	"github.com/GameplanePanel/gameplane/operator/internal/verify"
)

// notedBundle is a fixture bundle with release notes.
func notedBundle(name, version string, releases ...modulenotes.Release) fakeArtifact {
	b := fixtureBundle(name, version, name)
	text, err := modulenotes.Render(releases)
	if err != nil {
		panic(err)
	}
	b.files[modsrc.FileChangelog] = text
	return b
}

func note(version string, important bool) modulenotes.Release {
	return modulenotes.Release{Version: version, Important: important, Notes: "Notes of " + version + "."}
}

func withModuleReconcilerNamespace(fake *fakeOCI, ns string) setupReconciler {
	return func(mgr manager.Manager) error {
		return (&ModuleReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), Namespace: ns, NewFetcher: fakeOCIFetcher(fake)}).SetupWithManager(mgr)
	}
}

// offer publishes version as the newest of the source's only module.
func offer(t *testing.T, source string, e gameplanev1alpha1.ModuleEntry) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		src := getModuleSource(t, source)
		src.Status.Modules = []gameplanev1alpha1.ModuleEntry{e}
		return k8sClient.Status().Update(context.Background(), src)
	}); err != nil {
		t.Fatalf("offer %s: %v", e.LatestVersion, err)
	}
}

func editModule(t *testing.T, name string, edit func(*gameplanev1alpha1.ModuleSpec)) {
	t.Helper()
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		mod := getModule(t, name)
		edit(&mod.Spec)
		return k8sClient.Update(context.Background(), mod)
	}); err != nil {
		t.Fatalf("edit module: %v", err)
	}
}

func createFollowing(t *testing.T, source string) string {
	t.Helper()
	mod := &gameplanev1alpha1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: uniqueName("follows")},
		Spec:       gameplanev1alpha1.ModuleSpec{Source: corev1.LocalObjectReference{Name: source}, Name: "mc"},
	}
	if err := k8sClient.Create(context.Background(), mod); err != nil {
		t.Fatalf("create module: %v", err)
	}
	deleteCleanup(t, mod)
	return mod.Name
}

// moduleAt reports whether the Module is Ready on applied and holds held.
func moduleAt(t *testing.T, name, applied, held string) (bool, string) {
	t.Helper()
	got := getModule(t, name)
	waiting := ""
	if got.Status.HeldUpdate != nil {
		waiting = got.Status.HeldUpdate.Version
	}
	return got.Status.Phase == gameplanev1alpha1.ModulePhaseReady && got.Status.AppliedVersion == applied && waiting == held &&
			got.Status.ObservedGeneration == got.Generation && conditionTrue(got.Status.Conditions, gameplanev1alpha1.ModuleConditionUpdateHeld) == (held != ""),
		fmt.Sprintf("phase=%s applied=%s held=%q error=%q", got.Status.Phase, got.Status.AppliedVersion, waiting, got.Status.LastError)
}

func TestModule_FollowingWaitsBeforeImportantNote(t *testing.T) {
	ns := newNamespace(t)
	fake := newFakeOCI()
	startMgr(t, ns, withModuleReconcilerNamespace(fake, ns))
	const ref = "local/test/mc"
	entry := func(latest, state string, important []string, versions ...string) gameplanev1alpha1.ModuleEntry {
		return gameplanev1alpha1.ModuleEntry{
			Name: "mc", Reference: ref, Versions: versions, LatestVersion: latest, Digest: "sha256:mc-" + latest,
			ChangelogState: state, ImportantVersions: important,
		}
	}
	fake.putBundle(ref, "1.0.0", notedBundle("mc", "1.0.0", note("1.0.0", false)))
	fake.putBundle(ref, "1.1.0", notedBundle("mc", "1.1.0", note("1.1.0", false), note("1.0.0", false)))
	fake.putBundle(ref, "2.0.0", notedBundle("mc", "2.0.0", note("2.0.0", true), note("1.1.0", false), note("1.0.0", false)))
	source := uniqueName("modsrc")
	createIndexedSource(t, source, "local/test", fake, []gameplanev1alpha1.ModuleEntry{entry("1.0.0", "Available", nil, "1.0.0")})
	first, second := createFollowing(t, source), createFollowing(t, source)
	for _, name := range []string{first, second} {
		eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "") })
	}

	// An ordinary and an important version arrive together: take the first, then wait.
	offer(t, source, entry("2.0.0", "Available", []string{"2.0.0"}, "2.0.0", "1.1.0", "1.0.0"))
	eventually(t, func() (bool, string) { return moduleAt(t, first, "1.1.0", "2.0.0") })
	eventually(t, func() (bool, string) { return moduleAt(t, second, "1.1.0", "2.0.0") })

	// Waiting downloads nothing, also when only the installed version is gone.
	pulls := fake.pullCount()
	offer(t, source, entry("2.0.0", "Available", []string{"2.0.0"}, "2.0.0"))
	editModule(t, first, func(s *gameplanev1alpha1.ModuleSpec) { s.AcceptedVersion = "1.5.0" })
	eventually(t, func() (bool, string) { return moduleAt(t, first, "1.1.0", "2.0.0") })
	if got := fake.pullCount(); got != pulls {
		t.Errorf("a held module pulled %d bundles", got-pulls)
	}

	// Each copy is confirmed by itself.
	editModule(t, first, func(s *gameplanev1alpha1.ModuleSpec) { s.AcceptedVersion = "2.0.0" })
	eventually(t, func() (bool, string) { return moduleAt(t, first, "2.0.0", "") })
	if got := getModule(t, first).Spec.Version; got != "" {
		t.Errorf("spec.version = %q, want the module to keep following", got)
	}
	if ok, msg := moduleAt(t, second, "1.1.0", "2.0.0"); !ok {
		t.Errorf("the other copy moved: %s", msg)
	}

	// Pinning a version is a decision too.
	editModule(t, second, func(s *gameplanev1alpha1.ModuleSpec) { s.Version = "2.0.0" })
	eventually(t, func() (bool, string) { return moduleAt(t, second, "2.0.0", "") })
}

// The catalog can come from an operator that did not read release notes.
func TestModule_FollowingChecksTheDownloadedNotes(t *testing.T) {
	ns := newNamespace(t)
	fake := newFakeOCI()
	startMgr(t, ns, withModuleReconcilerNamespace(fake, ns))
	const ref = "local/test/mc"
	fake.putBundle(ref, "1.0.0", fixtureBundle("mc", "1.0.0", "MC"))
	damaged := fixtureBundle("mc", "1.1.0", "MC")
	damaged.files[modsrc.FileChangelog] = []byte("releases: nonsense\n")
	fake.putBundle(ref, "1.1.0", damaged)
	fake.putBundle(ref, "2.0.0", notedBundle("mc", "2.0.0", note("2.0.0", true)))
	source := uniqueName("modsrc")
	entry := gameplanev1alpha1.ModuleEntry{Name: "mc", Reference: ref, Versions: []string{"1.0.0"}, LatestVersion: "1.0.0"}
	createIndexedSource(t, source, "local/test", fake, []gameplanev1alpha1.ModuleEntry{entry})
	name := createFollowing(t, source)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "") })

	entry.Versions, entry.LatestVersion = []string{"1.1.0", "1.0.0"}, "1.1.0"
	offer(t, source, entry)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "1.1.0") })
	if held := getModule(t, name).Status.HeldUpdate; held.Reason != gameplanev1alpha1.HeldNotesInvalid {
		t.Errorf("held = %+v, want unreadable notes", held)
	}

	entry.Versions, entry.LatestVersion = []string{"2.0.0", "1.1.0", "1.0.0"}, "2.0.0"
	offer(t, source, entry)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "2.0.0") })
}

// The version before an important one is checked in its bundle too.
func TestModule_FollowingChecksTheNotesOfAnEarlierVersion(t *testing.T) {
	ns := newNamespace(t)
	fake := newFakeOCI()
	startMgr(t, ns, withModuleReconcilerNamespace(fake, ns))
	const ref = "local/test/mc"
	fake.putBundle(ref, "1.0.0", fixtureBundle("mc", "1.0.0", "MC"))
	fake.putBundle(ref, "1.1.0", notedBundle("mc", "1.1.0", note("1.1.0", true)))
	fake.putBundle(ref, "2.0.0", notedBundle("mc", "2.0.0", note("2.0.0", true)))
	source := uniqueName("modsrc")
	entry := gameplanev1alpha1.ModuleEntry{Name: "mc", Reference: ref, Versions: []string{"1.0.0"}, LatestVersion: "1.0.0"}
	createIndexedSource(t, source, "local/test", fake, []gameplanev1alpha1.ModuleEntry{entry})
	name := createFollowing(t, source)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "") })

	entry.Versions, entry.LatestVersion = []string{"2.0.0", "1.1.0", "1.0.0"}, "2.0.0"
	entry.ChangelogState, entry.ImportantVersions = "Available", []string{"2.0.0"}
	offer(t, source, entry)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "1.1.0") })
}

func TestModule_StoresInstalledNotes(t *testing.T) {
	ns := newNamespace(t)
	fake := newFakeOCI()
	startMgr(t, ns, withModuleReconcilerNamespace(fake, ns))
	const ref = "local/test/mc"
	fake.putBundle(ref, "1.0.0", notedBundle("mc", "1.0.0", note("1.0.0", false)))
	fake.putBundle(ref, "1.1.0", fixtureBundle("mc", "1.1.0", "MC"))
	source := uniqueName("modsrc")
	entry := gameplanev1alpha1.ModuleEntry{Name: "mc", Reference: ref, Versions: []string{"1.0.0"}, LatestVersion: "1.0.0", Digest: "sha256:mc-1.0.0", ChangelogState: "Available"}
	createIndexedSource(t, source, "local/test", fake, []gameplanev1alpha1.ModuleEntry{entry})
	name := createFollowing(t, source)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "") })

	key := types.NamespacedName{Namespace: ns, Name: modulenotes.InstalledName(name)}
	var cm corev1.ConfigMap
	if err := k8sClient.Get(context.Background(), key, &cm); err != nil {
		t.Fatalf("stored notes: %v", err)
	}
	if cm.Annotations[modulenotes.AnnotationDigest] != entry.Digest || cm.Labels[gameplanev1alpha1.LabelModuleChangelog] != gameplanev1alpha1.ChangelogInstalled ||
		!hasSoleController(&cm, getTemplateByName(t, name), "GameTemplate") {
		t.Errorf("stored notes = %+v", cm.ObjectMeta)
	}

	// The next version ships no notes, so the old ones must not stay.
	entry.Versions, entry.LatestVersion, entry.Digest, entry.ChangelogState = []string{"1.1.0", "1.0.0"}, "1.1.0", "sha256:mc-1.1.0", "None"
	offer(t, source, entry)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.1.0", "") })
	eventually(t, func() (bool, string) {
		err := k8sClient.Get(context.Background(), key, &corev1.ConfigMap{})
		return err != nil, fmt.Sprintf("get stored notes: %v", err)
	})
}

// The notes of the installed version stay readable when the source is gone.
func TestModule_KeepsInstalledNotesWithoutSource(t *testing.T) {
	ns := newNamespace(t)
	fake := newFakeOCI()
	startMgr(t, ns, withModuleReconcilerNamespace(fake, ns))
	const ref = "local/test/mc"
	fake.putBundle(ref, "1.0.0", notedBundle("mc", "1.0.0", note("1.0.0", false)))
	source := uniqueName("modsrc")
	src := createIndexedSource(t, source, "local/test", fake, []gameplanev1alpha1.ModuleEntry{{
		Name: "mc", Reference: ref, Versions: []string{"1.0.0"}, LatestVersion: "1.0.0", Digest: "sha256:mc-1.0.0", ChangelogState: "Available",
	}})
	name := createFollowing(t, source)
	eventually(t, func() (bool, string) { return moduleAt(t, name, "1.0.0", "") })

	if err := k8sClient.Delete(context.Background(), src); err != nil {
		t.Fatalf("delete source: %v", err)
	}
	// The changed spec makes the operator look for the source again.
	editModule(t, name, func(spec *gameplanev1alpha1.ModuleSpec) { spec.AcceptedVersion = "1.0.0" })
	eventually(t, func() (bool, string) {
		got := getModule(t, name)
		return got.Status.Phase == gameplanev1alpha1.ModulePhaseFailed, fmt.Sprintf("phase=%s", got.Status.Phase)
	})
	var cm corev1.ConfigMap
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: modulenotes.InstalledName(name)}, &cm); err != nil {
		t.Errorf("stored notes without the source: %v", err)
	}
}

func TestModuleSource_StoresOfferedNotes(t *testing.T) {
	ns := newNamespace(t)
	fake := newFakeOCI()
	startMgr(t, ns, func(mgr manager.Manager) error {
		return (&ModuleSourceReconciler{
			Client: mgr.GetClient(), Scheme: mgr.GetScheme(), Namespace: ns, NewFetcher: fakeOCIFetcher(fake),
			NewVerifier: func(context.Context, *gameplanev1alpha1.ModuleSource) (verify.Verifier, error) {
				return verify.Nop{}, nil
			},
		}).SetupWithManager(mgr)
	})
	fake.putBundle("local/test/noted", "2.0.0", notedBundle("noted", "2.0.0", note("2.0.0", true), note("1.0.0", false)))
	fake.putBundle("local/test/plain", "1.0.0", fixtureBundle("plain", "1.0.0", "Plain"))
	damaged := fixtureBundle("damaged", "1.0.0", "Damaged")
	damaged.files[modsrc.FileChangelog] = []byte("nonsense")
	fake.putBundle("local/test/damaged", "1.0.0", damaged)
	fake.putBundle("local/test/foreign", "1.0.0", notedBundle("foreign", "1.0.0", note("1.0.0", false)))

	name := uniqueName("notes")
	foreign := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: modulenotes.OfferedName(name, "foreign")},
		Data:       map[string]string{"mine": "kept"},
	}
	if err := k8sClient.Create(context.Background(), foreign); err != nil {
		t.Fatal(err)
	}
	src := &gameplanev1alpha1.ModuleSource{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: gameplanev1alpha1.ModuleSourceSpec{Type: gameplanev1alpha1.ModuleSourceTypeOCI, OCI: &gameplanev1alpha1.OCISourceSpec{
			URL: "local/test", Modules: []gameplanev1alpha1.ModuleRef{{Name: "noted"}, {Name: "plain"}, {Name: "damaged"}, {Name: "foreign"}},
		}},
	}
	if err := k8sClient.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	deleteCleanup(t, src)
	want := map[string]string{"noted": "Available", "plain": "None", "damaged": "Invalid", "foreign": "Invalid"}
	eventually(t, func() (bool, string) {
		got := map[string]string{}
		for _, e := range getModuleSource(t, name).Status.Modules {
			got[e.Name] = e.ChangelogState
		}
		return fmt.Sprint(got) == fmt.Sprint(want), fmt.Sprintf("states = %v", got)
	})
	if e := byName(getModuleSource(t, name).Status.Modules, "noted"); fmt.Sprint(e.ImportantVersions) != "[2.0.0]" {
		t.Errorf("important = %v", e.ImportantVersions)
	}
	var kept corev1.ConfigMap
	if err := k8sClient.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: foreign.Name}, &kept); err != nil || kept.Data["mine"] != "kept" || len(kept.Data) != 1 {
		t.Errorf("foreign ConfigMap = %v, %v", kept.Data, err)
	}
	key := types.NamespacedName{Namespace: ns, Name: modulenotes.OfferedName(name, "noted")}
	var stored corev1.ConfigMap
	if err := k8sClient.Get(context.Background(), key, &stored); err != nil || stored.Annotations[modulenotes.AnnotationDigest] != "sha256:noted-2.0.0" {
		t.Fatalf("stored notes = %+v, %v", stored.ObjectMeta, err)
	}

	// A module that leaves the source takes its notes along.
	if err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cur := getModuleSource(t, name)
		cur.Spec.OCI.Modules = []gameplanev1alpha1.ModuleRef{{Name: "plain"}}
		return k8sClient.Update(context.Background(), cur)
	}); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() (bool, string) {
		err := k8sClient.Get(context.Background(), key, &corev1.ConfigMap{})
		return err != nil, "the notes are still stored"
	})
}
