package controller

import (
	"context"
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
)

// The controller-runtime fake does not allocate UIDs on create.
type moduleProofClient struct{ client.Client }

func (c moduleProofClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if tmpl, ok := obj.(*gp.GameTemplate); ok {
		tmpl.UID = "template-uid"
	}
	return c.Client.Create(ctx, obj, opts...)
}

func TestVerifiedModuleSnapshotWaitsForProof(t *testing.T) {
	ctx := t.Context()
	r, gs, tmpl := revisionFixture(t)
	mod := &gp.Module{ObjectMeta: metav1.ObjectMeta{Name: "signed", UID: "module-uid"}}
	installer := &ModuleReconciler{Client: moduleProofClient{r.Client}, Scheme: r.Scheme, Namespace: "keys",
		FetchOptions: modsrc.Options{ConfigMapNamespace: "module-data"}}
	gs.Spec.TemplateRef.Name = mod.Name
	for _, version := range []string{"1", "2"} {
		tmpl.Spec.Image = "example.invalid/game:" + version
		content, err := json.Marshal(tmpl)
		if err != nil {
			t.Fatal(err)
		}
		bundle := &modsrc.Bundle{TemplateYAML: content, Digest: "sha256:" + version}
		installed, err := installer.applyTemplate(ctx, mod, bundle, version, "catalog", true)
		if err != nil {
			t.Fatal(err)
		}
		// Reconcile between the spec write and the proof attachment.
		if _, err := r.saveTemplateSnapshot(ctx, gs, installed); err == nil {
			t.Fatal("froze a pending identity into an immutable snapshot")
		}
		if err := installer.recordAccessProof(ctx, mod, installed, "oci:catalog/game#publisher", bundle.Digest); err != nil {
			t.Fatal(err)
		}
		proof := installed.Annotations[provenance.ProofAnnotation]
		var cm corev1.ConfigMap
		if err := r.Get(ctx, client.ObjectKey{Namespace: "module-data", Name: proof}, &cm); err != nil {
			t.Fatal(err)
		}
		var record provenance.TemplateProof
		if err := json.Unmarshal([]byte(cm.Data["proof.json"]), &record); err != nil {
			t.Fatal(err)
		}
		digest, err := provenance.SpecDigest(installed.Spec)
		if err != nil || record.Name() != proof || record.TemplateUID != "template-uid" || record.ModuleUID != string(mod.UID) ||
			record.SpecDigest != digest || record.Bundle != bundle.Digest || !metav1.IsControlledBy(&cm, mod) {
			t.Fatalf("proof does not match the installed template: %+v, %v", record, err)
		}
		revision, err := r.saveTemplateSnapshot(ctx, gs, installed)
		if err != nil {
			t.Fatal(err)
		}
		got, err := loadTemplateSnapshot(ctx, r.Client, gs, revision)
		if err != nil || got.Annotations[provenance.ProofAnnotation] != proof {
			t.Fatalf("snapshot lost verified origin %s: %v", proof, err)
		}
		// A cached valid proof cannot cover a foreign live record.
		cm.OwnerReferences[0].APIVersion = "unrelated.example/v1"
		installer.APIReader = fake.NewClientBuilder().WithScheme(r.Scheme).WithObjects(&cm).Build()
		if err := installer.recordAccessProof(ctx, mod, installed, record.Identity, record.Bundle); err == nil {
			t.Fatal("reattached proof from a foreign controller")
		}
		installer.APIReader = nil
		invalid := installed.DeepCopy()
		invalid.Annotations[provenance.ProofAnnotation] = ""
		if _, err := r.saveTemplateSnapshot(ctx, gs, invalid); err == nil {
			t.Fatal("silently treated empty proof as unsigned")
		}
		invalid = installed.DeepCopy()
		invalid.OwnerReferences = nil
		if _, err := r.saveTemplateSnapshot(ctx, gs, invalid); err == nil {
			t.Fatal("silently stripped a proof lacking an owner")
		}
	}
}
