package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/GameplanePanel/gameplane/modulenotes"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/modsrc"
	"github.com/GameplanePanel/gameplane/operator/internal/verify"
)

// changelogVerifyWorkers bounds the signature checks that run at the same time.
// They only wait for the registry, and the first index of a large source has to
// check every module that ships notes.
const changelogVerifyWorkers = 8

// errForeignChangelog reports a ConfigMap of the expected name that Gameplane
// does not own. It is never overwritten.
var errForeignChangelog = errors.New("a ConfigMap of the same name is not owned by Gameplane")

// storeChangelogs keeps the release notes of every newest version in the cluster
// and records on each entry what the notes say. prev is the catalog of the
// previous index; an entry whose bundle did not change keeps its result. The
// ConfigMaps are written before the caller publishes the entries, so a reader
// never finds a state without its text. It reports whether a write failed and
// the index should run again soon.
func (r *ModuleSourceReconciler) storeChangelogs(ctx context.Context, src *gameplanev1alpha1.ModuleSource, fetcher modsrc.Fetcher,
	prev, entries []gameplanev1alpha1.ModuleEntry, changelogs map[string][]byte, sameSpec bool,
) (retry bool) {
	var pending []*gameplanev1alpha1.ModuleEntry
	for i := range entries {
		e := &entries[i]
		if e.LatestVersion == "" {
			// Not indexed this time. Its stored notes stay for the next index.
			continue
		}
		if old := byCatalogName(prev, e.Name); sameSpec && old != nil && r.changelogCurrent(ctx, src, old, e) {
			e.ChangelogState, e.ImportantVersions = old.ChangelogState, old.ImportantVersions
			continue
		}
		pending = append(pending, e)
	}

	// Read the notes that the fetcher did not return with the index.
	texts := make(map[string][]byte, len(pending))
	pending = slices.DeleteFunc(pending, func(e *gameplanev1alpha1.ModuleEntry) bool {
		text, known := changelogs[e.Name]
		if !known {
			b, err := fetcher.Pull(ctx, e.Name, e.LatestVersion)
			if err != nil || b.Digest != e.Digest {
				// Unknown until the next index; the install checks the bundle.
				log.FromContext(ctx).Info("release notes not read", "source", src.Name, "module", e.Name, "error", err)
				return true
			}
			text = b.Changelog
		}
		texts[e.Name] = text
		return false
	})

	unverified := r.unverifiedChangelogs(ctx, src, pending, texts)
	for _, e := range pending {
		state, important, err := r.storeChangelog(ctx, src, e, texts[e.Name], unverified[e.Name])
		if err != nil {
			log.FromContext(ctx).Error(err, "release notes not stored", "source", src.Name, "module", e.Name)
			retry = true
		}
		e.ChangelogState, e.ImportantVersions = string(state), important
	}
	if err := r.pruneChangelogs(ctx, src, entries); err != nil {
		log.FromContext(ctx).Error(err, "unable to remove old release notes", "source", src.Name)
		retry = true
	}
	return retry
}

// changelogCurrent reports whether the result of the previous index still holds.
// A failed signature check and unusable notes are always looked at again: the
// signature can arrive later, and a read error or a ConfigMap that is in the way
// can be gone.
func (r *ModuleSourceReconciler) changelogCurrent(ctx context.Context, src *gameplanev1alpha1.ModuleSource, old, e *gameplanev1alpha1.ModuleEntry) bool {
	if e.Digest == "" || old.Digest != e.Digest || old.LatestVersion != e.LatestVersion {
		return false
	}
	switch modulenotes.State(old.ChangelogState) {
	case modulenotes.StateNone:
		return true
	case modulenotes.StateAvailable:
		var cm corev1.ConfigMap
		err := r.Get(ctx, r.changelogKey(src, e.Name), &cm)
		return err == nil && hasSoleController(&cm, src, "ModuleSource") && cm.Annotations[modulenotes.AnnotationDigest] == e.Digest &&
			cm.Data[modulenotes.FileName] != ""
	default:
		return false
	}
}

// storeChangelog writes, or removes, the stored notes of one entry.
func (r *ModuleSourceReconciler) storeChangelog(ctx context.Context, src *gameplanev1alpha1.ModuleSource, e *gameplanev1alpha1.ModuleEntry, text []byte, unverified bool) (modulenotes.State, []string, error) {
	key := r.changelogKey(src, e.Name)
	drop := func(state modulenotes.State) (modulenotes.State, []string, error) {
		if err := deleteChangelog(ctx, r.Client, key, src, "ModuleSource"); err != nil {
			if state == modulenotes.StateNone {
				// It is final and would keep the next index from trying again.
				state = modulenotes.StateUnknown
			}
			return state, nil, err
		}
		return state, nil, nil
	}
	if text == nil {
		return drop(modulenotes.StateNone)
	}
	if unverified {
		return drop(modulenotes.StateUnverified)
	}
	notes, err := modulenotes.Parse(text, e.LatestVersion)
	if err != nil {
		log.FromContext(ctx).Info("release notes cannot be read", "source", src.Name, "module", e.Name, "problem", err.Error())
		return drop(modulenotes.StateInvalid)
	}
	err = writeChangelog(ctx, r.Client, r.Scheme, changelogRecord{
		key: key, owner: src, ownerKind: "ModuleSource", label: gameplanev1alpha1.ChangelogOffered,
		source: src.Name, module: e.Name, digest: e.Digest, text: text,
	})
	if errors.Is(err, errForeignChangelog) {
		// Nobody can read the notes, and waiting does not change that.
		log.FromContext(ctx).Error(err, "release notes not stored", "configMap", key)
		return modulenotes.StateInvalid, nil, nil
	}
	if err != nil {
		return modulenotes.StateUnknown, nil, err
	}
	return modulenotes.StateAvailable, notes.ImportantVersions(), nil
}

// unverifiedChangelogs checks the signature of every bundle whose notes are about
// to be shown, and returns the modules that fail. The install checks it again.
func (r *ModuleSourceReconciler) unverifiedChangelogs(ctx context.Context, src *gameplanev1alpha1.ModuleSource, entries []*gameplanev1alpha1.ModuleEntry, texts map[string][]byte) map[string]bool {
	failed := map[string]bool{}
	entries = slices.DeleteFunc(slices.Clone(entries), func(e *gameplanev1alpha1.ModuleEntry) bool { return texts[e.Name] == nil })
	if src.Spec.Verify == nil || len(entries) == 0 {
		return failed
	}
	verifier, err := r.verifierFor(ctx, src)
	if err != nil {
		log.FromContext(ctx).Error(err, "release notes not verified", "source", src.Name)
		for _, e := range entries {
			failed[e.Name] = true
		}
		return failed
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		slot = make(chan struct{}, changelogVerifyWorkers)
	)
	for _, e := range entries {
		slot <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slot; wg.Done() }()
			if err := verifier.Verify(ctx, e.Reference, e.Digest); err != nil {
				log.FromContext(ctx).Info("release notes not verified", "source", src.Name, "module", e.Name, "error", err.Error())
				mu.Lock()
				failed[e.Name] = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return failed
}

// pruneChangelogs removes the stored notes of modules that left the catalog.
func (r *ModuleSourceReconciler) pruneChangelogs(ctx context.Context, src *gameplanev1alpha1.ModuleSource, entries []gameplanev1alpha1.ModuleEntry) error {
	var cms corev1.ConfigMapList
	if err := r.List(ctx, &cms, client.InNamespace(moduleConfigMapNamespace(r.FetchOptions, r.Namespace)),
		client.MatchingLabels{gameplanev1alpha1.LabelModuleChangelog: gameplanev1alpha1.ChangelogOffered}); err != nil {
		return fmt.Errorf("list release notes: %w", err)
	}
	keep := make(map[string]bool, len(entries))
	for i := range entries {
		keep[modulenotes.OfferedName(src.Name, entries[i].Name)] = true
	}
	var errs []error
	for i := range cms.Items {
		cm := &cms.Items[i]
		if !keep[cm.Name] && hasSoleController(cm, src, "ModuleSource") {
			errs = append(errs, deleteChangelog(ctx, r.Client, client.ObjectKeyFromObject(cm), src, "ModuleSource"))
		}
	}
	return errors.Join(errs...)
}

func (r *ModuleSourceReconciler) changelogKey(src *gameplanev1alpha1.ModuleSource, module string) types.NamespacedName {
	return types.NamespacedName{Namespace: moduleConfigMapNamespace(r.FetchOptions, r.Namespace), Name: modulenotes.OfferedName(src.Name, module)}
}

func (r *ModuleSourceReconciler) verifierFor(ctx context.Context, src *gameplanev1alpha1.ModuleSource) (verify.Verifier, error) {
	if r.NewVerifier != nil {
		return r.NewVerifier(ctx, src)
	}
	return verify.Build(ctx, r.Client, r.Namespace, src)
}

// changelogRecord is one ConfigMap with release notes.
type changelogRecord struct {
	key                    types.NamespacedName
	owner                  client.Object
	ownerKind, label       string
	source, module, digest string
	text                   []byte
}

// writeChangelog stores c when it differs from what is there. The text stays
// exactly as the author wrote it.
func writeChangelog(ctx context.Context, cl client.Client, scheme *runtime.Scheme, c changelogRecord) error {
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: c.key.Name, Namespace: c.key.Namespace}}
	_, err := controllerutil.CreateOrUpdate(ctx, cl, cm, func() error {
		if c.owner.GetDeletionTimestamp() != nil || !newOrControlledBy(cm, c.owner, c.ownerKind) {
			return errForeignChangelog
		}
		cm.Labels = map[string]string{gameplanev1alpha1.LabelModuleChangelog: c.label}
		cm.Annotations = map[string]string{
			modulenotes.AnnotationSource: c.source,
			modulenotes.AnnotationModule: c.module,
			modulenotes.AnnotationDigest: c.digest,
		}
		cm.Data = map[string]string{modulenotes.FileName: string(c.text)}
		cm.BinaryData = nil
		return controllerutil.SetControllerReference(c.owner, cm, scheme)
	})
	if err != nil {
		return fmt.Errorf("write ConfigMap %s: %w", c.key, err)
	}
	return nil
}

// deleteChangelog removes stored notes that owner controls, and leaves any other
// ConfigMap of that name alone.
func deleteChangelog(ctx context.Context, cl client.Client, key types.NamespacedName, owner client.Object, ownerKind string) error {
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, key, &cm); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !hasSoleController(&cm, owner, ownerKind) || cm.DeletionTimestamp != nil {
		return nil
	}
	if err := cl.Delete(ctx, &cm, client.Preconditions{UID: &cm.UID, ResourceVersion: &cm.ResourceVersion}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete ConfigMap %s: %w", key, err)
	}
	return nil
}
