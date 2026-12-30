package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// adoptSnapshotOrigin gives a snapshot saved before v0.7.0 the origin of the
// installed template. Without one the panel offers no quick action or metric
// for the server. The caller has checked that the installed content hashes to
// the pinned revision, so neither the workload nor the revision changes.
//
// The record is immutable and has to be replaced. A pass that stops between
// the delete and the create leaves no snapshot, so a missing one is written
// again from the same content. Any other content still fails closed.
func (r *GameServerReconciler) adoptSnapshotOrigin(ctx context.Context, gs *gameplanev1alpha1.GameServer, installed *gameplanev1alpha1.GameTemplate, pin string) error {
	if installed.UID == "" || installed.DeletionTimestamp != nil {
		return nil
	}
	var cm corev1.ConfigMap
	err := r.wipeReader().Get(ctx, client.ObjectKey{Namespace: gs.Namespace, Name: templateSnapshotName(gs, pin)}, &cm)
	missing := apierrors.IsNotFound(err)
	if err != nil && !missing {
		return fmt.Errorf("read template snapshot origin: %w", err)
	}
	if !missing {
		if cm.Data["access-template-uid"] != "" {
			return nil
		}
		// An unfinished operation may be reading this snapshot.
		if _, held, err := lifecycleOwner(gs); err != nil || held {
			return err
		}
		// Never replace a foreign or corrupt record.
		if _, err := loadTemplateSnapshot(ctx, r.wipeReader(), gs, pin); err != nil {
			return err
		}
	}
	if known, err := r.templateOriginKnown(ctx, installed); err != nil || !known {
		return err
	}
	if !missing {
		if err := r.Delete(ctx, &cm, client.Preconditions{UID: &cm.UID, ResourceVersion: &cm.ResourceVersion}); client.IgnoreNotFound(err) != nil {
			return fmt.Errorf("replace template snapshot without origin: %w", err)
		}
	}
	if _, err := r.saveTemplateSnapshot(ctx, gs, installed); err != nil {
		return fmt.Errorf("record template snapshot origin: %w", err)
	}
	return nil
}

// templateOriginKnown reports whether the template's origin is final. Right
// after the upgrade a module from a verified source has no proof yet, and a
// snapshot saved then would stay unsigned.
func (r *GameServerReconciler) templateOriginKnown(ctx context.Context, tmpl *gameplanev1alpha1.GameTemplate) (bool, error) {
	if proof, declared := tmpl.Annotations[provenance.ProofAnnotation]; declared {
		return proof != "" && proof != provenance.PendingProof, nil
	}
	owner := templateModuleController(tmpl)
	if owner == nil {
		return true, nil
	}
	var mod gameplanev1alpha1.Module
	if err := r.wipeReader().Get(ctx, client.ObjectKey{Name: owner.Name}, &mod); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	var src gameplanev1alpha1.ModuleSource
	if err := r.wipeReader().Get(ctx, client.ObjectKey{Name: mod.Spec.Source.Name}, &src); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return mod.UID == owner.UID && src.Spec.Verify == nil, nil
}
