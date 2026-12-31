package modsrc

import (
	"context"
	"fmt"

	"github.com/GameplanePanel/gameplane/bundlefetch/source"
	gameplanev1alpha1 "github.com/GameplanePanel/gameplane/operator/api/v1alpha1"
)

// OCIClient is the transport slice of *oci.Client the OCI fetcher
// needs. An interface so tests can swap in an in-process fake.
type OCIClient = source.OCIClient

// NewOCI builds a Fetcher over one OCI registry prefix. modules is the
// explicit list from the ModuleSource spec — registries cannot be
// enumerated portably, so OCI sources never auto-discover.
func NewOCI(cli OCIClient, url string, modules []string) Fetcher {
	return &ociFetcher{cli: cli, url: url, modules: modules}
}

type ociFetcher struct {
	cli     OCIClient
	url     string
	modules []string
}

func (f *ociFetcher) Index(ctx context.Context) ([]gameplanev1alpha1.ModuleEntry, []string, error) {
	entries, _, warnings, err := f.IndexChangelogs(ctx)
	return entries, warnings, err
}

func (f *ociFetcher) IndexChangelogs(ctx context.Context) ([]gameplanev1alpha1.ModuleEntry, map[string][]byte, []string, error) {
	changelogs := make(map[string][]byte, len(f.modules))
	entries := make([]gameplanev1alpha1.ModuleEntry, 0, len(f.modules))
	var warnings []string
	var firstErr error
	for _, name := range f.modules {
		ref := source.OCIRef(f.url, name)
		entry, changelog, err := f.indexModule(ctx, name, ref)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("index %s: %v", name, err))
			if firstErr == nil {
				firstErr = err
			}
			// Keep a stub entry so the UI shows the failure inline.
			entries = append(entries, gameplanev1alpha1.ModuleEntry{Name: name, Reference: ref})
			continue
		}
		entries = append(entries, entry)
		changelogs[name] = changelog
	}
	// Every module errored: the registry itself is almost certainly
	// unreachable. Treat as total failure so the source isn't published
	// as a healthy catalog of empty stubs.
	if len(f.modules) > 0 && len(warnings) == len(f.modules) {
		return nil, nil, nil, fmt.Errorf("all %d module(s) failed to index: %w", len(f.modules), firstErr)
	}
	return entries, changelogs, warnings, nil
}

// indexModule lists tags for a module and probes its latest version to
// pick up display metadata and its raw release notes.
func (f *ociFetcher) indexModule(ctx context.Context, name, ref string) (gameplanev1alpha1.ModuleEntry, []byte, error) {
	tags, err := source.ListVersions(ctx, f.cli, ref)
	if err != nil {
		return gameplanev1alpha1.ModuleEntry{}, nil, err
	}
	entry := gameplanev1alpha1.ModuleEntry{
		Name:      name,
		Reference: ref,
		Versions:  tags,
	}
	if len(tags) == 0 {
		return entry, nil, fmt.Errorf("no semver tags found at %s", ref)
	}
	entry.LatestVersion = tags[0]

	bundle, err := f.Pull(ctx, name, entry.LatestVersion)
	if err != nil {
		return entry, nil, fmt.Errorf("pull metadata for %s:%s: %w", ref, entry.LatestVersion, err)
	}
	if bundle.Metadata.Name != name {
		return entry, nil, fmt.Errorf("bundle metadata name %q != source ref name %q", bundle.Metadata.Name, name)
	}
	entry.DisplayName = bundle.Metadata.DisplayName
	entry.Summary = bundle.Metadata.Summary
	entry.Game = bundle.Metadata.Game
	entry.Categories = bundle.Metadata.Categories
	entry.Icon = bundle.Metadata.Icon
	entry.Homepage = bundle.Metadata.Homepage
	// Record the latest bundle's digest so the module controller can detect
	// content drift behind a reused tag/version (dir and upload sources do
	// the same); without it entry.Digest stays empty and the controller's
	// digest comparison is skipped.
	entry.Digest = bundle.Digest
	// Stable order on output so unchanged inputs produce no status churn.
	source.SortVersionsDesc(entry.Versions)
	return entry, bundle.Changelog, nil
}

func (f *ociFetcher) Pull(ctx context.Context, name, version string) (*Bundle, error) {
	digest, files, err := source.PullFiles(ctx, f.cli, f.url, name, version)
	if err != nil {
		return nil, err
	}
	return FromFiles(digest, files)
}
