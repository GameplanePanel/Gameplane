package controller

import (
	"maps"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

const (
	runs = gameplanev1alpha1.AnnotationServerModuleVersion
	seen = gameplanev1alpha1.AnnotationServerNotesSeen
)

func TestRecordModuleVersion(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	record := func(effective *gameplanev1alpha1.GameTemplate) {
		t.Helper()
		if err := r.recordModuleVersion(t.Context(), gs, effective); err != nil {
			t.Fatal(err)
		}
		var stored gameplanev1alpha1.GameServer
		if err := r.Get(t.Context(), client.ObjectKeyFromObject(gs), &stored); err != nil {
			t.Fatal(err)
		}
		if !maps.Equal(stored.Annotations, gs.Annotations) || stored.ResourceVersion != gs.ResourceVersion {
			t.Fatalf("stored %v at %s, in memory %v at %s", stored.Annotations, stored.ResourceVersion, gs.Annotations, gs.ResourceVersion)
		}
	}
	want := func(version, settled string) {
		t.Helper()
		if gs.Annotations[runs] != version || gs.Annotations[seen] != settled {
			t.Fatalf("runs %q, seen %q; want %q, %q", gs.Annotations[runs], gs.Annotations[seen], version, settled)
		}
	}
	publish := func(version, image string) {
		t.Helper()
		tmpl.Labels = map[string]string{gameplanev1alpha1.LabelManagedBy: gameplanev1alpha1.ManagedByModule, gameplanev1alpha1.LabelModuleVersion: version}
		tmpl.Spec.Image = image
		if err := r.Update(t.Context(), tmpl); err != nil {
			t.Fatal(err)
		}
	}

	record(tmpl.DeepCopy())
	want("", "") // not from a module

	publish("1.0.0", tmpl.Spec.Image)
	old := tmpl.DeepCopy()
	record(old)
	want("1.0.0", "1.0.0")
	before := gs.ResourceVersion
	record(old)
	if gs.ResourceVersion != before {
		t.Error("an unchanged version was written again")
	}

	// The server waits for the new template and keeps its version.
	publish("2.0.0", "example.invalid/game:new")
	record(old)
	want("1.0.0", "1.0.0")

	// It takes the template. What its owner has seen does not move.
	record(tmpl.DeepCopy())
	want("2.0.0", "1.0.0")

	if err := r.Delete(t.Context(), tmpl); err != nil {
		t.Fatal(err)
	}
	record(old)
	want("2.0.0", "1.0.0")
}

// A server can take a version while the catalog already offers the next one.
func TestServerModuleVersionOfSnapshot(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	gs.Annotations[runs] = "1.0.0"
	publish := func(version string) {
		tmpl.Labels = map[string]string{gameplanev1alpha1.LabelManagedBy: gameplanev1alpha1.ManagedByModule, gameplanev1alpha1.LabelModuleVersion: version}
		tmpl.Spec.Image = "example.invalid/game:" + version
	}
	publish("2.0.0")
	revision, err := r.saveTemplateSnapshot(t.Context(), gs, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	publish("3.0.0")
	effective, err := loadTemplateSnapshot(t.Context(), r.Client, gs, revision)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := serverModuleVersion(gs, effective, tmpl); err != nil || got != "2.0.0" {
		t.Errorf("got %q, %v; want the version of the snapshot", got, err)
	}
}

// A version that changes nothing in the template keeps the snapshot and its older
// label. The recorded version stays when the next one changes the content.
func TestServerModuleVersionAfterUnchangedContent(t *testing.T) {
	r, gs, tmpl := revisionFixture(t)
	publish := func(version, image string) {
		t.Helper()
		tmpl.Labels = map[string]string{gameplanev1alpha1.LabelManagedBy: gameplanev1alpha1.ManagedByModule, gameplanev1alpha1.LabelModuleVersion: version}
		tmpl.Spec.Image = image
		if err := r.Update(t.Context(), tmpl); err != nil {
			t.Fatal(err)
		}
	}
	publish("1.0.0", "example.invalid/game:old")
	revision, err := r.saveTemplateSnapshot(t.Context(), gs, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	effective, err := loadTemplateSnapshot(t.Context(), r.Client, gs, revision)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ version, image string }{
		{"1.1.0", "example.invalid/game:old"}, {"2.0.0", "example.invalid/game:new"},
	} {
		publish(step.version, step.image)
		if err := r.recordModuleVersion(t.Context(), gs, effective); err != nil {
			t.Fatal(err)
		}
		if gs.Annotations[runs] != "1.1.0" {
			t.Errorf("module at %s: the server runs %q, want 1.1.0", step.version, gs.Annotations[runs])
		}
	}
}

func TestServerModuleVersionWithoutRecord(t *testing.T) {
	installed := &gameplanev1alpha1.GameTemplate{}
	installed.Labels = map[string]string{gameplanev1alpha1.LabelManagedBy: gameplanev1alpha1.ManagedByModule, gameplanev1alpha1.LabelModuleVersion: "2.0.0"}
	installed.Spec.Version = "2.0.0"
	for version, want := range map[string]string{"1.4.0": "1.4.0", "old": ""} {
		effective := &gameplanev1alpha1.GameTemplate{}
		effective.Spec.Version = version
		got, _, err := serverModuleVersion(&gameplanev1alpha1.GameServer{}, effective, installed)
		if err != nil || got != want {
			t.Errorf("template version %q: got %q, %v; want %q", version, got, err, want)
		}
	}
}
