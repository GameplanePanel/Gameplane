package controller

import (
	"context"
	"errors"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/GameplanePanel/gameplane/bundlefetch/provenance"
	"github.com/GameplanePanel/gameplane/modulenotes"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
)

// confirmedUpTo is the version up to which a Module's release notes are settled:
// the installed one, or spec.acceptedVersion when that is newer.
func confirmedUpTo(mod *gameplanev1alpha1.Module) string {
	applied, accepted := mod.Status.AppliedVersion, mod.Spec.AcceptedVersion
	if modulenotes.ValidVersion(accepted) && modulenotes.Compare(accepted, applied) > 0 {
		return accepted
	}
	return applied
}

// canHold reports whether the release notes of target may keep mod where it is.
// A pinned version is a decision already made, the first install replaces
// nothing, and versions that are not semantic have no order.
func canHold(mod *gameplanev1alpha1.Module, target string) bool {
	applied := mod.Status.AppliedVersion
	return mod.Spec.Version == "" && modulenotes.ValidVersion(applied) && modulenotes.ValidVersion(target) &&
		modulenotes.Compare(target, applied) > 0
}

// followVersion picks the version that a Module without spec.version moves to.
// That is the newest offered one, unless an important release note on the way
// there is not confirmed: then it is the newest version before that note, which
// can be the installed one, and held describes what waits.
//
// With unreadable notes nobody knows which older version is safe, so the Module
// stays where it is.
func followVersion(mod *gameplanev1alpha1.Module, entry *gameplanev1alpha1.ModuleEntry) (version string, held *gameplanev1alpha1.HeldModuleUpdate) {
	latest := entry.LatestVersion
	if !canHold(mod, latest) {
		return latest, nil
	}
	state, floor := modulenotes.State(entry.ChangelogState), confirmedUpTo(mod)
	if state == modulenotes.StateUnverified || !modulenotes.NeedsConfirmation(state, entry.ImportantVersions, floor, latest) {
		// The install itself refuses a bundle that fails its signature check.
		return latest, nil
	}
	held = heldUpdate(state, entry.ImportantVersions, floor, latest, entry.Digest)
	version = mod.Status.AppliedVersion
	if state != modulenotes.StateAvailable {
		return version, held
	}
	for _, v := range entry.Versions {
		if modulenotes.ValidVersion(v) && modulenotes.Compare(v, version) > 0 && modulenotes.Compare(v, latest) < 0 &&
			!modulenotes.NeedsConfirmation(state, entry.ImportantVersions, floor, v) {
			version = v
		}
	}
	return version, held
}

func heldUpdate(state modulenotes.State, important []string, floor, version, digest string) *gameplanev1alpha1.HeldModuleUpdate {
	held := &gameplanev1alpha1.HeldModuleUpdate{Version: version, Digest: digest, Reason: gameplanev1alpha1.HeldNotesInvalid}
	if state == modulenotes.StateAvailable {
		held.Reason = gameplanev1alpha1.HeldImportantNotes
		held.ImportantVersions = modulenotes.ImportantBetween(important, floor, version)
	}
	return held
}

// heldByBundle checks the notes of a downloaded followed version. The catalog can
// be older than the bundle, or come from an operator that did not read notes.
func heldByBundle(mod *gameplanev1alpha1.Module, bundle *modsrc.Bundle, version string) *gameplanev1alpha1.HeldModuleUpdate {
	if !canHold(mod, version) || bundle.Changelog == nil {
		return nil
	}
	state, important := modulenotes.StateInvalid, []string(nil)
	if notes, err := modulenotes.Parse(bundle.Changelog, version); err == nil {
		state, important = modulenotes.StateAvailable, notes.ImportantVersions()
	}
	floor := confirmedUpTo(mod)
	if !modulenotes.NeedsConfirmation(state, important, floor, version) {
		return nil
	}
	return heldUpdate(state, important, floor, version, bundle.Digest)
}

// setHeldUpdate records held on the status, or clears it when nothing waits.
func setHeldUpdate(mod *gameplanev1alpha1.Module, held *gameplanev1alpha1.HeldModuleUpdate) {
	mod.Status.HeldUpdate = held
	if held == nil {
		meta.RemoveStatusCondition(&mod.Status.Conditions, gameplanev1alpha1.ModuleConditionUpdateHeld)
		return
	}
	// The reasons are string literals: the condition-ids guard reads them.
	cond := metav1.Condition{
		Type: gameplanev1alpha1.ModuleConditionUpdateHeld, Status: metav1.ConditionTrue, Reason: "ImportantNotes",
		Message: "version " + held.Version + " waits for a confirmation; important notes: " + strings.Join(held.ImportantVersions, ", "),
	}
	if held.Reason == gameplanev1alpha1.HeldNotesInvalid {
		cond = metav1.Condition{
			Type: gameplanev1alpha1.ModuleConditionUpdateHeld, Status: metav1.ConditionTrue, Reason: "NotesInvalid",
			Message: "version " + held.Version + " waits for a confirmation; its release notes cannot be read",
		}
	}
	cond.ObservedGeneration = mod.Generation
	mod.Status.Conditions = upsertCondition(mod.Status.Conditions, cond)
}

// settleHeld keeps a Module on its installed version while an update waits. It
// needs no download: the installed template is still there and is the one that
// the spec asks for. It returns that template, or nil when
// the installed version has to be applied again.
func (r *ModuleReconciler) settleHeld(ctx context.Context, mod *gameplanev1alpha1.Module, src *gameplanev1alpha1.ModuleSource) (*gameplanev1alpha1.GameTemplate, error) {
	if mod.Status.AppliedTemplate != mod.Name || (mod.Spec.Digest != "" && mod.Spec.Digest != mod.Status.AppliedDigest) {
		return nil, nil
	}
	var tmpl gameplanev1alpha1.GameTemplate
	if err := r.apiReader().Get(ctx, types.NamespacedName{Name: mod.Name}, &tmpl); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	proof := tmpl.Annotations[provenance.ProofAnnotation]
	if !ownedBy(&tmpl, mod) || tmpl.DeletionTimestamp != nil ||
		tmpl.Labels[gameplanev1alpha1.LabelModuleSource] != src.Name ||
		tmpl.Labels[gameplanev1alpha1.LabelModuleName] != mod.Spec.Name ||
		tmpl.Labels[gameplanev1alpha1.LabelModuleVersion] != mod.Status.AppliedVersion ||
		tmpl.Annotations[gameplanev1alpha1.LabelModuleDigest] != mod.Status.AppliedDigest ||
		proof == provenance.PendingProof || (src.Spec.Verify != nil && proof == "") {
		return nil, nil
	}
	mod.Status.Phase = gameplanev1alpha1.ModulePhaseReady
	mod.Status.LastError = ""
	mod.Status.ObservedGeneration = mod.Generation
	setModuleApplied(mod, mod.Status.AppliedVersion)
	return &tmpl, nil
}

// finishHeld records a waiting update and finishes the installed version's
// pending texts. They need a download, so only while the source offers it.
func (r *ModuleReconciler) finishHeld(ctx context.Context, mod *gameplanev1alpha1.Module, before *gameplanev1alpha1.ModuleStatus, installed *gameplanev1alpha1.GameTemplate, src *gameplanev1alpha1.ModuleSource, entry *gameplanev1alpha1.ModuleEntry) (ctrl.Result, error) {
	if err := r.updateStatusIfChanged(ctx, mod, before); err != nil {
		return ctrl.Result{}, err
	}
	if !slices.Contains(entry.Versions, mod.Status.AppliedVersion) {
		return ctrl.Result{}, nil
	}
	return r.finishPendingLocales(ctx, mod, installed, src, entry.Reference), nil
}

// hasInstalledChangelog reports whether notes are stored for tmpl. A failed read
// counts as yes: the caller then asks for one more pass.
func (r *ModuleReconciler) hasInstalledChangelog(ctx context.Context, tmpl *gameplanev1alpha1.GameTemplate) bool {
	var cm corev1.ConfigMap
	err := r.Get(ctx, types.NamespacedName{Namespace: r.moduleConfigMapNamespace(), Name: modulenotes.InstalledName(tmpl.Name)}, &cm)
	if err != nil {
		return !apierrors.IsNotFound(err)
	}
	return hasSoleController(&cm, tmpl, "GameTemplate")
}

// storeInstalledChangelog keeps the notes of the installed bundle, for the
// module's history and the servers that use its template. Notes are an extra, so
// the caller retries a failure and never fails the install: readers compare the
// digest and fall back to the notes that the source offers.
func (r *ModuleReconciler) storeInstalledChangelog(ctx context.Context, mod *gameplanev1alpha1.Module, tmpl *gameplanev1alpha1.GameTemplate, bundle *modsrc.Bundle, version string) error {
	key := types.NamespacedName{Namespace: r.moduleConfigMapNamespace(), Name: modulenotes.InstalledName(tmpl.Name)}
	var err error
	if _, perr := modulenotes.Parse(bundle.Changelog, version); bundle.Changelog == nil || perr != nil {
		err = deleteChangelog(ctx, r.Client, key, tmpl, "GameTemplate")
	} else {
		err = writeChangelog(ctx, r.Client, r.Scheme, changelogRecord{
			key: key, owner: tmpl, ownerKind: "GameTemplate", label: gameplanev1alpha1.ChangelogInstalled,
			source: mod.Spec.Source.Name, module: mod.Spec.Name, digest: bundle.Digest, text: bundle.Changelog,
		})
	}
	if errors.Is(err, errForeignChangelog) {
		// Trying again does not change that.
		log.FromContext(ctx).Error(err, "release notes of the installed version not stored", "module", mod.Name)
		return nil
	}
	return err
}
