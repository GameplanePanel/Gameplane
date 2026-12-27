package kube

import (
	"encoding/json"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
)

func TestDeclaredAccessProofNeverFallsBackToInstallation(t *testing.T) {
	const namespace = "custom-installation-data"
	for _, mode := range []string{"verified", "unsigned", "empty", "pending", "missing", "another-namespace", "invalid-owner", "extra-owner", "foreign-record", "extra-record-owner", "mutable", "deleting", "corrupt", "changed-spec", "rewritten", "empty-module", "unknown-format"} {
		t.Run(mode, func(t *testing.T) {
			spec := map[string]any{"game": "arena", "image": "games/arena"}
			digest, err := provenance.SpecDigest(spec)
			if err != nil {
				t.Fatal(err)
			}
			immutable := true
			controller := metav1.OwnerReference{Kind: "Module", APIVersion: "gameplane.local/v1alpha1", Name: "installed", UID: "mod-uid", Controller: &immutable}
			tmpl := &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
			tmpl.SetUID("instance")
			tmpl.SetName("installed")
			tmpl.SetOwnerReferences([]metav1.OwnerReference{controller})
			proof := provenance.TemplateProof{Identity: "oci:repo.example/arena#spki-sha256:publisher", Bundle: "sha256:verified", ModuleUID: "mod-uid", TemplateUID: "instance", SpecDigest: digest}
			if mode == "empty-module" {
				proof.ModuleUID = ""
			}
			if mode == "unknown-format" {
				proof.Identity = "unexpected"
			}
			raw, err := json.Marshal(proof)
			if err != nil {
				t.Fatal(err)
			}
			tmpl.SetAnnotations(map[string]string{provenance.ProofAnnotation: proof.Name()})
			record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: proof.Name(), Namespace: namespace, OwnerReferences: []metav1.OwnerReference{controller}}, Immutable: &immutable, Data: map[string]string{"proof.json": string(raw)}}
			switch mode {
			case "unsigned":
				tmpl.SetAnnotations(nil)
			case "empty":
				tmpl.SetAnnotations(map[string]string{provenance.ProofAnnotation: ""})
			case "pending":
				tmpl.SetAnnotations(map[string]string{provenance.ProofAnnotation: provenance.PendingProof})
			case "missing":
				record.Name = "unrelated"
			case "another-namespace":
				record.Namespace = "another"
			case "invalid-owner":
				tmpl.SetOwnerReferences(nil)
			case "extra-owner":
				tmpl.SetOwnerReferences(append(tmpl.GetOwnerReferences(), metav1.OwnerReference{Kind: "Other"}))
			case "foreign-record":
				record.OwnerReferences[0].UID = "previous"
			case "extra-record-owner":
				record.OwnerReferences = append(record.OwnerReferences, metav1.OwnerReference{Kind: "Other"})
			case "mutable":
				record.Immutable = nil
			case "deleting":
				now := metav1.Now()
				record.DeletionTimestamp = &now
			case "corrupt":
				record.Data["proof.json"] = "invalid"
			case "changed-spec":
				spec["image"] = "games/new"
			case "rewritten":
				record.Data["proof.json"] = `{"identity":"another",` + string(raw[1:])
			}
			client := &Client{Typed: fake.NewClientset(record)}
			got, err := ResolveAccessTemplate(t.Context(), client, namespace, "cluster", tmpl, "games/arena", "/data")
			switch mode {
			case "verified":
				if err != nil || got.Identity != proof.Identity {
					t.Fatalf("verified identity %q %v", got.Identity, err)
				}
			case "unsigned":
				if err != nil || got.Identity != "installation:cluster/instance" {
					t.Fatalf("local identity %q %v", got.Identity, err)
				}
			default:
				if err == nil || got.Identity != "" || got.Reviewable || len(got.Definitions) != 0 {
					t.Fatalf("accepted declared proof: %+v %v", got, err)
				}
			}
		})
	}
}
