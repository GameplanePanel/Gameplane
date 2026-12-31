package modsrc

import (
	"cmp"
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	bfoci "github.com/GameplanePanel/gameplane/bundlefetch/oci"
	"github.com/GameplanePanel/gameplane/bundlefetch/source"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
	"github.com/GameplanePanel/gameplane/operator/internal/oci"
	"github.com/GameplanePanel/gameplane/operator/internal/secretscope"
)

// Fetcher is one ModuleSource's view of its backing store. Index builds
// the catalog; Pull fetches one module bundle for installation.
//
// Index error contract: a non-nil error means the source as a whole is
// unreachable and no catalog should be published. Per-module failures
// are NOT errors — the failed module appears in the returned entries as
// a stub (Name + Reference, no versions) and a human-readable warning
// is appended, so one bad module never blanks the whole catalog.
type Fetcher interface {
	Index(ctx context.Context) (entries []gameplanev1alpha1.ModuleEntry, warnings []string, err error)
	Pull(ctx context.Context, name, version string) (*Bundle, error)
}

// ChangelogIndexer is a Fetcher that also returns the raw changelog.yaml of each
// module it read during the index, keyed by module name, so the caller does not
// have to pull every bundle a second time. A module that was read and ships no
// file has a nil value; a module that could not be read has no key.
type ChangelogIndexer interface {
	IndexChangelogs(ctx context.Context) (entries []gameplanev1alpha1.ModuleEntry, changelogs map[string][]byte, warnings []string, err error)
}

// Index reads the catalog and the changelogs of f. The changelogs are nil when f
// cannot return them.
func Index(ctx context.Context, f Fetcher) (entries []gameplanev1alpha1.ModuleEntry, changelogs map[string][]byte, warnings []string, err error) {
	if ci, ok := f.(ChangelogIndexer); ok {
		return ci.IndexChangelogs(ctx)
	}
	entries, warnings, err = f.Index(ctx)
	return entries, nil, warnings, err
}

// Options carries operator-level configuration that individual fetchers
// need (set from CLI flags, not from the ModuleSource spec).
type Options struct {
	// LocalRoot is the base directory that local-type sources resolve
	// their relative paths under. Empty disables local sources.
	LocalRoot string
	// ConfigMapNamespace holds uploaded bundles and published translations.
	// Empty uses the module credential namespace.
	ConfigMapNamespace string
}

// ForSource builds the Fetcher for a ModuleSource based on its type.
// namespace selects module credential Secrets.
func ForSource(ctx context.Context, c client.Client, namespace string, src *gameplanev1alpha1.ModuleSource, opts Options) (Fetcher, error) {
	switch src.Spec.Type {
	// Empty matches pre-defaulting objects constructed in Go (the API
	// server always defaults type to "oci").
	case gameplanev1alpha1.ModuleSourceTypeOCI, "":
		spec := src.Spec.OCI
		if spec == nil {
			return nil, fmt.Errorf("spec.oci is required when spec.type is oci")
		}
		creds, err := oci.CredentialFromSecret(ctx, c, namespace, spec.PullSecretRef)
		if err != nil {
			return nil, fmt.Errorf("resolve credentials: %w", err)
		}
		names := make([]string, 0, len(spec.Modules))
		for _, m := range spec.Modules {
			if allowed(m.Name, src.Spec.Allow) {
				names = append(names, m.Name)
			}
		}
		return NewOCI(bfoci.New(creds, spec.Insecure), spec.URL, names), nil
	case gameplanev1alpha1.ModuleSourceTypeGit:
		spec := src.Spec.Git
		if spec == nil {
			return nil, fmt.Errorf("spec.git is required when spec.type is git")
		}
		return newGit(ctx, c, namespace, spec, src.Spec.Allow)
	case gameplanev1alpha1.ModuleSourceTypeLocal:
		spec := src.Spec.Local
		if spec == nil {
			return nil, fmt.Errorf("spec.local is required when spec.type is local")
		}
		return newLocal(opts.LocalRoot, spec.Path, src.Spec.Allow)
	case gameplanev1alpha1.ModuleSourceTypeHTTP:
		spec := src.Spec.HTTP
		if spec == nil {
			return nil, fmt.Errorf("spec.http is required when spec.type is http")
		}
		return newHTTP(ctx, c, namespace, spec, src.Spec.Allow)
	case gameplanev1alpha1.ModuleSourceTypeUpload:
		return newUpload(c, cmp.Or(opts.ConfigMapNamespace, namespace), src.Spec.Allow), nil
	default:
		return nil, fmt.Errorf("unknown source type %q", src.Spec.Type)
	}
}

// A ModuleSource writer controls both the Secret reference and the URL. Only
// the Secret's owner can authorize sending its contents to that destination.
func readSourceCredential(ctx context.Context, c client.Reader, namespace, name, annotation, sourceURL string) (*corev1.Secret, error) {
	secret, err := secretscope.ReadModuleSecret(ctx, c, namespace, name)
	if err != nil {
		return nil, err
	}
	if sourceURL == "" || secret.Annotations[annotation] != sourceURL {
		return nil, fmt.Errorf("credential Secret requires annotation %s matching the source URL", annotation)
	}
	return secret, nil
}

// allowed reports whether name passes the source's allow-list. Entries
// are exact names or path.Match globs; an empty list allows everything.
func allowed(name string, allow []string) bool { return source.Allowed(name, allow) }
