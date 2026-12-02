package controller

import (
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// A main-volume backup records the template, its revision and the game version
// the server ran, so a downloaded archive names them (spec 041 FR-004). The
// manifest stays a primary-volume one: no format version, no volume policy.
func TestBackupManifestRecordsProvenanceForPrimaryCapture(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = appsv1.AddToScheme(scheme)
	_ = batchv1.AddToScheme(scheme)
	_ = gameplanev1alpha1.AddToScheme(scheme)
	gs := &gameplanev1alpha1.GameServer{ObjectMeta: metav1.ObjectMeta{Name: "mc", Namespace: "games", UID: "mc-uid"},
		Spec: gameplanev1alpha1.GameServerSpec{TemplateRef: gameplanev1alpha1.GameTemplateRef{Name: "minecraft-java"}, Version: "1.21.4"}}
	tmpl := &gameplanev1alpha1.GameTemplate{ObjectMeta: metav1.ObjectMeta{Name: "minecraft-java"},
		Spec: gameplanev1alpha1.GameTemplateSpec{Versions: []gameplanev1alpha1.GameVersion{{ID: "1.21.1"}, {ID: "1.21.4"}}}}
	b := &gameplanev1alpha1.Backup{ObjectMeta: metav1.ObjectMeta{Name: "copy", Namespace: "games", UID: "backup-uid"},
		Spec: gameplanev1alpha1.BackupSpec{ServerRef: gameplanev1alpha1.LocalObjectRef{Name: gs.Name}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(b).WithObjects(gs, tmpl, b).Build()
	r := &BackupReconciler{Client: c, APIReader: c, Scheme: scheme}
	if err := r.recordBackupManifest(t.Context(), b, gs); err != nil {
		t.Fatal(err)
	}
	_, revision, err := templateSnapshot(tmpl)
	if err != nil {
		t.Fatal(err)
	}
	m := b.Status.CaptureManifest
	if m == nil || m.State != "Recorded" {
		t.Fatalf("manifest not recorded: %+v", m)
	}
	if m.TemplateName != "minecraft-java" || m.TemplateRevision != revision || m.GameVersion != "1.21.4" {
		t.Fatalf("provenance = %q %q %q, want minecraft-java %s 1.21.4", m.TemplateName, m.TemplateRevision, m.GameVersion, revision)
	}
	if m.FormatVersion != 0 || m.VolumePolicy != "" {
		t.Fatalf("primary capture marked as all-data: format %d policy %q", m.FormatVersion, m.VolumePolicy)
	}
	all, err := recoveryCaptureMode(b)
	if err != nil || all {
		t.Fatalf("recoveryCaptureMode = %v, %v; want primary restore", all, err)
	}

	// With no version chosen, the template's default version is recorded.
	gs.Spec.Version = ""
	tmpl.Spec.Versions[0].Default = true
	recorded := &gameplanev1alpha1.BackupCaptureManifest{}
	recordCaptureProvenance(recorded, gs, tmpl)
	if recorded.GameVersion != "1.21.1" {
		t.Fatalf("default version = %q, want 1.21.1", recorded.GameVersion)
	}
}
