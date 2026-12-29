package controller

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// legacySnapshotFixture is a server whose snapshot was saved by an operator
// that did not record origins yet, and its installed module template.
func legacySnapshotFixture(t *testing.T, verify *gp.VerifySpec) (*GameServerReconciler, *gp.GameServer, *gp.GameTemplate) {
	t.Helper()
	r, gs, tmpl := revisionFixture(t)
	src := &gp.ModuleSource{ObjectMeta: metav1.ObjectMeta{Name: "source"}, Spec: gp.ModuleSourceSpec{Verify: verify}}
	mod := &gp.Module{ObjectMeta: metav1.ObjectMeta{Name: "template", UID: "module-uid"}, Spec: gp.ModuleSpec{Source: corev1.LocalObjectReference{Name: "source"}, Name: "template"}}
	for _, obj := range []client.Object{src, mod} {
		if err := r.Create(t.Context(), obj); err != nil {
			t.Fatal(err)
		}
	}
	tmpl.UID = "template-uid"
	tmpl.OwnerReferences = []metav1.OwnerReference{*metav1.NewControllerRef(mod, gp.GroupVersion.WithKind("Module"))}
	if err := r.Update(t.Context(), tmpl); err != nil {
		t.Fatal(err)
	}
	return r, gs, tmpl
}

func snapshotData(t *testing.T, r *GameServerReconciler, gs *gp.GameServer) map[string]string {
	t.Helper()
	var cm corev1.ConfigMap
	key := client.ObjectKey{Namespace: gs.Namespace, Name: templateSnapshotName(gs, gs.Annotations[effectiveTemplateAnnotation])}
	if err := r.Get(t.Context(), key, &cm); err != nil {
		t.Fatal(err)
	}
	return cm.Data
}

func reconcileRevision(t *testing.T, r *GameServerReconciler, gs *gp.GameServer) {
	t.Helper()
	if _, _, err := r.reconcileTemplateRevision(t.Context(), gs); err != nil {
		t.Fatal(err)
	}
}

func TestLegacySnapshotAdoptsInstalledOrigin(t *testing.T) {
	r, gs, _ := legacySnapshotFixture(t, nil)
	pin := gs.Annotations[effectiveTemplateAnnotation]
	before := snapshotData(t, r, gs)
	if before["access-template-uid"] != "" {
		t.Fatal("fixture snapshot already has an origin")
	}
	reconcileRevision(t, r, gs)
	after := snapshotData(t, r, gs)
	if after["access-template-uid"] != "template-uid" || after["access-module-uid"] != "module-uid" {
		t.Fatalf("snapshot origin was not adopted: %v", after)
	}
	if gs.Annotations[effectiveTemplateAnnotation] != pin || after[templateSnapshotKey] != before[templateSnapshotKey] {
		t.Fatal("adopting the origin changed the pinned content")
	}
	if _, held, err := lifecycleOwner(gs); err != nil || held {
		t.Fatalf("adopting the origin started a rollout: held=%v err=%v", held, err)
	}
}

func TestLegacySnapshotWaitsForVerifiedOrigin(t *testing.T) {
	r, gs, tmpl := legacySnapshotFixture(t, &gp.VerifySpec{})
	reconcileRevision(t, r, gs)
	if uid := snapshotData(t, r, gs)["access-template-uid"]; uid != "" {
		t.Fatalf("snapshot adopted an unverified origin %q", uid)
	}
	tmpl.Annotations = map[string]string{provenance.ProofAnnotation: provenance.PendingProof}
	if err := r.Update(t.Context(), tmpl); err != nil {
		t.Fatal(err)
	}
	reconcileRevision(t, r, gs)
	if uid := snapshotData(t, r, gs)["access-template-uid"]; uid != "" {
		t.Fatalf("snapshot adopted a pending origin %q", uid)
	}
	tmpl.Annotations[provenance.ProofAnnotation] = "proof-record"
	if err := r.Update(t.Context(), tmpl); err != nil {
		t.Fatal(err)
	}
	reconcileRevision(t, r, gs)
	if data := snapshotData(t, r, gs); data["access-template-uid"] != "template-uid" || data["access-proof"] != "proof-record" {
		t.Fatalf("snapshot did not adopt the verified origin: %v", data)
	}
}

func TestLegacySnapshotKeepsOlderContent(t *testing.T) {
	r, gs, tmpl := legacySnapshotFixture(t, nil)
	tmpl.Spec.Image = "example.invalid/game:new"
	if err := r.Update(t.Context(), tmpl); err != nil {
		t.Fatal(err)
	}
	reconcileRevision(t, r, gs)
	if uid := snapshotData(t, r, gs)["access-template-uid"]; uid != "" {
		t.Fatalf("older content adopted the origin %q of a newer template", uid)
	}
}

func TestInterruptedOriginAdoptionResumes(t *testing.T) {
	r, gs, tmpl := legacySnapshotFixture(t, nil)
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: gs.Namespace, Name: templateSnapshotName(gs, gs.Annotations[effectiveTemplateAnnotation])}}
	if err := r.Delete(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
	reconcileRevision(t, r, gs)
	if uid := snapshotData(t, r, gs)["access-template-uid"]; uid != "template-uid" {
		t.Fatalf("missing snapshot was not written again: %q", uid)
	}

	// Different installed content must never stand in for a lost snapshot.
	if err := r.Delete(t.Context(), cm); err != nil {
		t.Fatal(err)
	}
	tmpl.Spec.Image = "example.invalid/game:new"
	if err := r.Update(t.Context(), tmpl); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.reconcileTemplateRevision(t.Context(), gs); err == nil {
		t.Fatal("lost snapshot was replaced with different content")
	}
}
