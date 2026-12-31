package controller

import (
	"context"
	"fmt"
	"maps"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/GameplanePanel/gameplane/modulenotes"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// recordModuleVersion keeps the module version that gs runs, and the version up
// to which its owner has seen the important release notes, as annotations.
// Neither is an input of the game's workload, so a change restarts nothing.
//
// The snapshot of a template carries the version beside its content: the content
// is identified by a hash, and one more field in it would restart every server.
func (r *GameServerReconciler) recordModuleVersion(ctx context.Context, gs *gameplanev1alpha1.GameServer, effective *gameplanev1alpha1.GameTemplate) error {
	var installed gameplanev1alpha1.GameTemplate
	err := r.Get(ctx, client.ObjectKey{Name: gs.Spec.TemplateRef.Name}, &installed)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read GameTemplate for the module version: %w", err)
	}
	version, revision, err := serverModuleVersion(gs, effective, &installed)
	if err != nil || version == "" {
		return err
	}
	annotations := maps.Clone(gs.Annotations)
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[gameplanev1alpha1.AnnotationServerModuleVersion] = version
	annotations[gameplanev1alpha1.AnnotationServerModuleRevision] = revision
	if annotations[gameplanev1alpha1.AnnotationServerNotesSeen] == "" {
		// The first record is the baseline. A new server has nothing to catch up
		// on, and a server from before this feature gets no old notices.
		annotations[gameplanev1alpha1.AnnotationServerNotesSeen] = version
	}
	if maps.Equal(annotations, gs.Annotations) {
		return nil
	}
	patched := gs.DeepCopy()
	patched.Annotations = annotations
	if err := r.Patch(ctx, patched, client.MergeFromWithOptions(gs, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("record module version: %w", err)
	}
	gs.Annotations, gs.ResourceVersion = patched.Annotations, patched.ResourceVersion
	return nil
}

// serverModuleVersion is the module version behind the template that gs runs, and
// the hash of that template's content. While gs waits for a newer template, that
// is the version recorded for the same content, or else the one kept with its
// snapshot: a module version that changed nothing in the template leaves the
// older label on the snapshot. The version is empty when the template does not
// come from a module.
func serverModuleVersion(gs *gameplanev1alpha1.GameServer, effective, installed *gameplanev1alpha1.GameTemplate) (version, revision string, err error) {
	if installed.Labels[gameplanev1alpha1.LabelManagedBy] != gameplanev1alpha1.ManagedByModule {
		return "", "", nil
	}
	_, want, err := templateSnapshot(installed)
	if err != nil {
		return "", "", err
	}
	_, got, err := templateSnapshot(effective)
	if err != nil {
		return "", "", err
	}
	if v := installed.Labels[gameplanev1alpha1.LabelModuleVersion]; got == want && modulenotes.ValidVersion(v) {
		return v, got, nil
	}
	recorded := gs.Annotations[gameplanev1alpha1.AnnotationServerModuleVersion]
	if recorded != "" && gs.Annotations[gameplanev1alpha1.AnnotationServerModuleRevision] == got {
		return recorded, got, nil
	}
	if v := effective.Labels[gameplanev1alpha1.LabelModuleVersion]; modulenotes.ValidVersion(v) {
		return v, got, nil
	}
	if recorded != "" {
		return recorded, got, nil
	}
	// Nothing recorded yet and the server runs an older template. Official
	// modules keep the version of the template equal to the module's.
	if v := effective.Spec.Version; modulenotes.ValidVersion(v) {
		return v, got, nil
	}
	return "", "", nil
}
