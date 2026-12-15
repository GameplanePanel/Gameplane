package controller

import (
	"context"
	"encoding/json"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	gp "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

func (r *ModuleReconciler) recordAccessProof(ctx context.Context, mod *gp.Module, tmpl *gp.GameTemplate, identity, bundle string) error {
	if !ownedBy(tmpl, mod) || tmpl.UID == "" || tmpl.DeletionTimestamp != nil || identity == "" || bundle == "" {
		return fmt.Errorf("incomplete verified module identity")
	}
	spec, err := provenance.SpecDigest(tmpl.Spec)
	if err != nil {
		return fmt.Errorf("digest effective template: %w", err)
	}
	proof := provenance.TemplateProof{Identity: identity, Bundle: bundle, TemplateUID: string(tmpl.UID), ModuleUID: string(mod.UID), SpecDigest: spec}
	raw, err := json.Marshal(proof)
	if err != nil {
		return fmt.Errorf("encode verified access origin: %w", err)
	}
	immutable := true
	record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: r.moduleConfigMapNamespace(), Name: proof.Name()}, Immutable: &immutable, Data: map[string]string{"proof.json": string(raw)}}
	if err := controllerutil.SetControllerReference(mod, record, r.Scheme); err != nil {
		return fmt.Errorf("bind proof to module: %w", err)
	}
	if err := r.Create(ctx, record); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("record verified module origin: %w", err)
		}
		var existing corev1.ConfigMap
		if err := r.apiReader().Get(ctx, client.ObjectKeyFromObject(record), &existing); err != nil {
			return fmt.Errorf("read existing access proof: %w", err)
		}
		if !immutableRecord(&existing, mod, "Module") || existing.Name != record.Name || existing.Namespace != record.Namespace || existing.Data["proof.json"] != string(raw) {
			return fmt.Errorf("existing access proof does not match verified module")
		}
	}
	base := tmpl.DeepCopy()
	if tmpl.Annotations == nil {
		tmpl.Annotations = map[string]string{}
	}
	tmpl.Annotations[provenance.ProofAnnotation] = proof.Name()
	if err := r.Patch(ctx, tmpl, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("attach verified module origin: %w", err)
	}
	return nil
}
