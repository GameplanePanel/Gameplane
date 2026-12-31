package handlers

import (
	"context"
	"fmt"
	"net/url"
	"slices"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/modulenotes"
)

// notesReader reads the release notes that the operator stored for modules
// (spec 059). namespace holds the module ConfigMaps.
type notesReader struct {
	k         *kube.Client
	namespace string
}

// moduleNotes is what is known about the notes of one bundle. log is never nil;
// it is empty unless state is StateAvailable.
type moduleNotes struct {
	state modulenotes.State
	log   *modulenotes.Changelog
}

func notesWithoutText(state modulenotes.State) moduleNotes {
	return moduleNotes{state: state, log: &modulenotes.Changelog{}}
}

// moduleOffer is the catalog entry of a module in one source.
type moduleOffer struct {
	source *unstructured.Unstructured
	row    map[string]any
	SourceRef
}

// offers reports whether the source offers version now.
func (o *moduleOffer) offers(version string) bool {
	return o != nil && (version == o.LatestVersion || slices.Contains(o.Versions, version))
}

func (o *moduleOffer) state() modulenotes.State {
	state, _ := o.row["changelogState"].(string)
	return modulenotes.State(state)
}

func (o *moduleOffer) important() []string {
	versions, _, _ := unstructured.NestedStringSlice(o.row, "importantVersions")
	return versions
}

func (o *moduleOffer) digest() string {
	digest, _ := o.row["digest"].(string)
	return digest
}

// homepage returns the module's page, or "" unless it is an https link. The
// address comes from the module's author.
func (o *moduleOffer) homepage() string {
	raw, _ := o.row["homepage"].(string)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return raw
}

func offerIn(src *unstructured.Unstructured, module string) *moduleOffer {
	for _, row := range sourcePackages(src) {
		if row["name"] == module {
			return &moduleOffer{source: src, row: row, SourceRef: moduleOffering(src, row)}
		}
	}
	return nil
}

// offer returns what source offers for module, or nil when it offers nothing.
func (n notesReader) offer(ctx context.Context, source, module string) (*moduleOffer, error) {
	src, err := n.k.Dynamic.Resource(kube.GVRModuleSource).Get(ctx, source, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read module source: %w", err)
	}
	if !identifiedCatalogObject(src, source) {
		return nil, nil
	}
	return offerIn(src, module), nil
}

// text returns the stored notes in the ConfigMap name, or "" when they are
// missing, belong to another bundle or are not owned by owner.
func (n notesReader) text(ctx context.Context, name, source, module, digest string, owner metav1.Object, ownerKind string) (string, error) {
	cm, err := n.k.Typed.CoreV1().ConfigMaps(n.namespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read release notes: %w", err)
	}
	if !storedNotesMatch(cm, source, module, digest) || !localeController(cm, owner, ownerKind) {
		return "", nil
	}
	return cm.Data[modulenotes.FileName], nil
}

func storedNotesMatch(cm *corev1.ConfigMap, source, module, digest string) bool {
	return cm.DeletionTimestamp == nil && digest != "" &&
		cm.Annotations[modulenotes.AnnotationSource] == source &&
		cm.Annotations[modulenotes.AnnotationModule] == module &&
		cm.Annotations[modulenotes.AnnotationDigest] == digest
}

// offered returns the notes of the newest version in o. Text that is announced
// but cannot be read counts as damaged, so an update never passes it silently.
func (n notesReader) offered(ctx context.Context, o *moduleOffer) (moduleNotes, error) {
	if o == nil {
		return notesWithoutText(modulenotes.StateUnknown), nil
	}
	if o.state() != modulenotes.StateAvailable {
		return notesWithoutText(o.state()), nil
	}
	name, _ := o.row["name"].(string)
	raw, err := n.text(ctx, modulenotes.OfferedName(o.Name, name), o.Name, name, o.digest(), o.source, "ModuleSource")
	if err != nil {
		return moduleNotes{}, err
	}
	if log, err := modulenotes.Parse([]byte(raw), o.LatestVersion); raw != "" && err == nil {
		return moduleNotes{state: modulenotes.StateAvailable, log: log}, nil
	}
	return notesWithoutText(modulenotes.StateInvalid), nil
}

// installed returns the notes of the installed bundle of mod. When that bundle
// has none of its own, the notes that its source offers stand in: they are
// cumulative, so they cover the installed version too.
func (n notesReader) installed(ctx context.Context, mod *unstructured.Unstructured, o *moduleOffer) (moduleNotes, error) {
	tmpl, err := n.k.Dynamic.Resource(kube.GVRs["templates"]).Get(ctx, mod.GetName(), metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return moduleNotes{}, fmt.Errorf("read module template: %w", err)
	}
	if err == nil && identifiedCatalogObject(tmpl, mod.GetName()) && localeController(tmpl, mod, "Module") {
		raw, err := n.text(ctx, modulenotes.InstalledName(tmpl.GetName()), strAt(mod, "spec", "source", "name"), strAt(mod, "spec", "name"),
			strAt(mod, "status", "appliedDigest"), tmpl, "GameTemplate")
		if err != nil {
			return moduleNotes{}, err
		}
		if log, err := modulenotes.Parse([]byte(raw), strAt(mod, "status", "appliedVersion")); raw != "" && err == nil {
			return moduleNotes{state: modulenotes.StateAvailable, log: log}, nil
		}
	}
	return n.offered(ctx, o)
}

// newerVersion reports whether moving from installed to target is an update.
// Versions that are not semantic have no order, so any other one counts.
func newerVersion(installed, target string) bool {
	if installed == "" || target == "" {
		return false
	}
	if modulenotes.ValidVersion(installed) && modulenotes.ValidVersion(target) {
		return modulenotes.Compare(target, installed) > 0
	}
	return target != installed
}
