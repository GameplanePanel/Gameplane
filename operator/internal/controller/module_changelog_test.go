package controller

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/GameplanePanel/gameplane/modulenotes"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
	"github.com/GameplanePanel/gameplane/operator/internal/verify"
)

func heldModule(applied, accepted, pinned string) *gameplanev1alpha1.Module {
	return &gameplanev1alpha1.Module{
		Spec:   gameplanev1alpha1.ModuleSpec{AcceptedVersion: accepted, Version: pinned},
		Status: gameplanev1alpha1.ModuleStatus{AppliedVersion: applied},
	}
}

func TestFollowVersion(t *testing.T) {
	full := make([]string, 50)
	for i := range full {
		full[i] = "2." + strconv.Itoa(99-i) + ".0"
	}
	important, invalid := gameplanev1alpha1.HeldImportantNotes, gameplanev1alpha1.HeldNotesInvalid
	cases := []struct {
		name      string
		applied   string
		accepted  string
		state     string
		important []string
		versions  []string // newest first; the first one is the latest
		want      string
		reason    string // "" means that nothing is held
		listed    []string
	}{
		{name: "ordinary version", applied: "1.0.0", state: "Available", versions: []string{"1.1.0", "1.0.0"}, want: "1.1.0"},
		{name: "important version", applied: "1.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0", "1.0.0"}, want: "1.0.0", reason: important, listed: []string{"2.0.0"}},
		{name: "ordinary version first, then wait", applied: "1.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0", "1.2.0", "1.1.0", "1.0.0"}, want: "1.2.0", reason: important, listed: []string{"2.0.0"}},
		{name: "important note behind an ordinary latest", applied: "1.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.1", "2.0.0", "1.0.0"}, want: "1.0.0", reason: important, listed: []string{"2.0.0"}},
		{name: "deleted older version", applied: "1.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0"}, want: "1.0.0", reason: important, listed: []string{"2.0.0"}},
		{name: "accepted below the note", applied: "1.0.0", accepted: "1.9.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0", "1.0.0"}, want: "1.0.0", reason: important, listed: []string{"2.0.0"}},
		{name: "accepted at the note", applied: "1.0.0", accepted: "2.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0", "1.0.0"}, want: "2.0.0"},
		{name: "accepted at the note, later ordinary version", applied: "1.0.0", accepted: "2.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.1", "2.0.0", "1.0.0"}, want: "2.0.1"},
		{name: "accepted one of two notes", applied: "1.0.0", accepted: "2.0.0", state: "Available", important: []string{"3.0.0", "2.0.0"}, versions: []string{"3.0.0", "2.0.0", "1.0.0"}, want: "2.0.0", reason: important, listed: []string{"3.0.0"}},
		{name: "old confirmation", applied: "2.0.0", accepted: "1.0.0", state: "Available", important: []string{"3.0.0", "2.0.0"}, versions: []string{"3.0.0", "2.0.0"}, want: "2.0.0", reason: important, listed: []string{"3.0.0"}},
		{name: "unreadable notes", applied: "1.0.0", state: "Invalid", versions: []string{"1.2.0", "1.1.0", "1.0.0"}, want: "1.0.0", reason: invalid},
		{name: "unreadable notes, accepted", applied: "1.0.0", accepted: "1.2.0", state: "Invalid", versions: []string{"1.2.0", "1.0.0"}, want: "1.2.0"},
		{name: "no notes", applied: "1.0.0", state: "None", versions: []string{"2.0.0", "1.0.0"}, want: "2.0.0"},
		{name: "not indexed yet", applied: "1.0.0", versions: []string{"2.0.0", "1.0.0"}, want: "2.0.0"},
		{name: "failed signature is left to the install", applied: "1.0.0", state: "Unverified", versions: []string{"2.0.0", "1.0.0"}, want: "2.0.0"},
		{name: "first install", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0", "1.0.0"}, want: "2.0.0"},
		{name: "same version", applied: "2.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0"}, want: "2.0.0"},
		{name: "source went back", applied: "3.0.0", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0"}, want: "2.0.0"},
		{name: "version without an order", applied: "nightly", state: "Available", important: []string{"2.0.0"}, versions: []string{"2.0.0"}, want: "2.0.0"},
		{name: "cut list", applied: "1.0.0", state: "Available", important: full, versions: []string{"2.99.0", "1.0.0"}, want: "1.0.0", reason: important, listed: full},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := &gameplanev1alpha1.ModuleEntry{
				LatestVersion: tc.versions[0], Versions: tc.versions, Digest: "sha256:new",
				ChangelogState: tc.state, ImportantVersions: tc.important,
			}
			got, held := followVersion(heldModule(tc.applied, tc.accepted, ""), entry)
			if got != tc.want {
				t.Errorf("version = %q, want %q", got, tc.want)
			}
			if tc.reason == "" {
				if held != nil {
					t.Errorf("held = %+v, want nothing", held)
				}
				return
			}
			want := &gameplanev1alpha1.HeldModuleUpdate{Version: tc.versions[0], Digest: "sha256:new", Reason: tc.reason, ImportantVersions: tc.listed}
			if held == nil || held.Version != want.Version || held.Digest != want.Digest || held.Reason != want.Reason || !slices.Equal(held.ImportantVersions, want.ImportantVersions) {
				t.Errorf("held = %+v, want %+v", held, want)
			}
		})
	}
}

func TestHeldByBundle(t *testing.T) {
	notes := func(mark string) []byte {
		return []byte("apiVersion: gameplane.local/module-changelog/v1\nreleases:\n  - {version: 2.0.0, " + mark + "notes: x}\n")
	}
	cases := []struct {
		name string
		mod  *gameplanev1alpha1.Module
		text []byte
		want string
	}{
		{"important", heldModule("1.0.0", "", ""), notes("important: true, "), gameplanev1alpha1.HeldImportantNotes},
		{"ordinary", heldModule("1.0.0", "", ""), notes(""), ""},
		{"damaged", heldModule("1.0.0", "", ""), []byte("nonsense"), gameplanev1alpha1.HeldNotesInvalid},
		{"no file", heldModule("1.0.0", "", ""), nil, ""},
		{"accepted", heldModule("1.0.0", "2.0.0", ""), notes("important: true, "), ""},
		{"pinned", heldModule("1.0.0", "", "2.0.0"), notes("important: true, "), ""},
		{"first install", heldModule("", "", ""), notes("important: true, "), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			held := heldByBundle(tc.mod, &modsrc.Bundle{Digest: "sha256:b", Changelog: tc.text}, "2.0.0")
			if (held == nil) != (tc.want == "") {
				t.Fatalf("held = %+v, want reason %q", held, tc.want)
			}
			if held != nil && (held.Reason != tc.want || held.Digest != "sha256:b") {
				t.Errorf("held = %+v", held)
			}
		})
	}
}

func TestSetHeldUpdate(t *testing.T) {
	mod := heldModule("1.0.0", "", "")
	for _, reason := range []string{gameplanev1alpha1.HeldImportantNotes, gameplanev1alpha1.HeldNotesInvalid} {
		held := &gameplanev1alpha1.HeldModuleUpdate{Version: "2.0.0", Reason: reason}
		setHeldUpdate(mod, held)
		cond := meta.FindStatusCondition(mod.Status.Conditions, gameplanev1alpha1.ModuleConditionUpdateHeld)
		if cond == nil || cond.Reason != reason || !reflect.DeepEqual(mod.Status.HeldUpdate, held) {
			t.Errorf("reason %s: condition = %+v, held = %+v", reason, cond, mod.Status.HeldUpdate)
		}
	}
	setHeldUpdate(mod, nil)
	if mod.Status.HeldUpdate != nil || len(mod.Status.Conditions) != 0 {
		t.Errorf("status = %+v, want nothing held", mod.Status)
	}
}

// A storage failure does not fail the install, and the notes are stored later
// without another version.
func TestInstalledNotesAreStoredAfterAFailure(t *testing.T) {
	const digest = "sha256:installed"
	src := &gameplanev1alpha1.ModuleSource{ObjectMeta: metav1.ObjectMeta{Name: "official", UID: "source-uid"}}
	src.Status.Modules = []gameplanev1alpha1.ModuleEntry{{Name: "mc", Reference: "r/mc", Versions: []string{"2.0.0"}, LatestVersion: "2.0.0", Digest: digest}}
	mod := &gameplanev1alpha1.Module{
		ObjectMeta: metav1.ObjectMeta{Name: "mc", UID: "module-uid", Generation: 1, Finalizers: []string{gameplanev1alpha1.ModuleFinalizer}},
		Spec:       gameplanev1alpha1.ModuleSpec{Source: corev1.LocalObjectReference{Name: src.Name}, Name: "mc"},
	}
	bundle := &modsrc.Bundle{
		Digest: digest, Changelog: []byte(offeredNotes),
		TemplateYAML: []byte("spec:\n  displayName: MC\n  game: mc\n  version: 2.0.0\n  image: ghcr.io/test/mc:2.0.0\n"),
	}
	broken := true
	s := scrapeScheme(t)
	cl := fake.NewClientBuilder().WithScheme(s).WithObjects(src, mod).WithStatusSubresource(mod, &gameplanev1alpha1.GameTemplate{}).
		WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok && broken {
				return errors.New("quota")
			}
			if obj.GetUID() == "" {
				obj.SetUID("uid-of-" + types.UID(obj.GetName()))
			}
			return c.Create(ctx, obj, opts...)
		}, Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			if _, ok := obj.(*corev1.ConfigMap); ok && broken {
				return errors.New("server is down")
			}
			return c.Delete(ctx, obj, opts...)
		}}).Build()
	r := &ModuleReconciler{
		Client: cl, Scheme: s, Namespace: "gp",
		NewFetcher: func(context.Context, *gameplanev1alpha1.ModuleSource) (modsrc.Fetcher, error) {
			return settleFetcher{bundle: bundle}, nil
		},
		NewVerifier: func(context.Context, *gameplanev1alpha1.ModuleSource) (verify.Verifier, error) {
			return verify.Nop{}, nil
		},
	}
	version := "2.0.0"
	reconcile := func() ctrl.Result {
		t.Helper()
		res, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(mod)})
		if err != nil {
			t.Fatal(err)
		}
		var got gameplanev1alpha1.Module
		if err := cl.Get(t.Context(), client.ObjectKeyFromObject(mod), &got); err != nil {
			t.Fatal(err)
		}
		if got.Status.Phase != gameplanev1alpha1.ModulePhaseReady || got.Status.AppliedVersion != version {
			t.Fatalf("status = %+v", got.Status)
		}
		return res
	}
	if res := reconcile(); res.RequeueAfter != retryLocalesAfter {
		t.Errorf("requeue after %s, want a retry", res.RequeueAfter)
	}
	broken = false
	if res := reconcile(); res.RequeueAfter != 0 {
		t.Errorf("requeue after %s once the notes are stored", res.RequeueAfter)
	}
	var cm corev1.ConfigMap
	if err := cl.Get(t.Context(), types.NamespacedName{Namespace: "gp", Name: modulenotes.InstalledName("mc")}, &cm); err != nil || cm.Data[modulenotes.FileName] != offeredNotes {
		t.Errorf("stored notes = %v, %v", cm.Data, err)
	}

	// The next bundle ships no notes. Removing the old ones is retried too.
	version, broken = "2.0.1", true
	bundle = &modsrc.Bundle{Digest: "sha256:next", TemplateYAML: bundle.TemplateYAML}
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(src), src); err != nil {
		t.Fatal(err)
	}
	src.Status.Modules[0].Versions, src.Status.Modules[0].LatestVersion, src.Status.Modules[0].Digest = []string{version}, version, bundle.Digest
	if err := cl.Update(t.Context(), src); err != nil {
		t.Fatal(err)
	}
	if res := reconcile(); res.RequeueAfter != retryLocalesAfter {
		t.Errorf("requeue after %s, want a retry of the removal", res.RequeueAfter)
	}
	broken = false
	if res := reconcile(); res.RequeueAfter != 0 {
		t.Errorf("requeue after %s once the notes are removed", res.RequeueAfter)
	}
	if err := cl.Get(t.Context(), client.ObjectKeyFromObject(&cm), &cm); !apierrors.IsNotFound(err) {
		t.Errorf("old notes: %v", err)
	}
}
