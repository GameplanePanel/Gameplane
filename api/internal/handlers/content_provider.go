package handlers

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func (p providerCfg) individualMods() bool {
	// Dependency-mode packs install through the individual mod route.
	return !p.modpacksOnly || p.modpacks != nil && p.modpacks.refEnv == ""
}

func catalogVersion(versions []registry.Version, id string) (registry.Version, bool) {
	var match registry.Version
	found := false
	for _, v := range versions {
		if v.ID != id {
			continue
		}
		if found {
			return registry.Version{}, false
		}
		match, found = v, true
	}
	return match, found
}

// A provider may ignore filters or return an untagged artifact. Check every
// declared dimension before accepting a file or an exact pack match.
func matchesRuntime(v registry.Version, loader, gameVersion string) bool {
	return (loader == "" || loaderRuns(loader, v)) && (gameVersion == "" || slices.Contains(v.GameVersions, gameVersion))
}

// publishedDimensions returns the loader and game version a provider can tag on
// its versions. A dimension the registry never publishes cannot be checked, so
// it is skipped rather than refusing every install.
func publishedDimensions(provider, loader, gameVersion string) (string, string) {
	switch provider {
	case "thunderstore", "umod", "spigot", "github":
		return "", ""
	case "factorio":
		return "", gameVersion
	}
	return loader, gameVersion
}

// Match the sidecar's effective host allowlist when previewing and resolving
// an artifact. Redirects and resolved IPs are checked by the downloader.
func catalogDownload(tmpl *unstructured.Unstructured, file access.ContentFile) bool {
	u, err := url.Parse(file.URL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil ||
		file.Name == "" || len(file.Name) > 200 || strings.HasPrefix(file.Name, ".") || strings.TrimSpace(file.Name) != file.Name ||
		strings.ContainsAny(file.Name, "/\\\x00\r\n") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	allowed, _, _ := unstructured.NestedStringSlice(tmpl.Object, "spec", "capabilities", "mods", "install", "allowedHosts")
	for _, raw := range allowed {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry != "" && (host == entry || strings.HasPrefix(entry, ".") && (host == entry[1:] || strings.HasSuffix(host, entry))) {
			return true
		}
	}
	return false
}

// ContentResolver verifies the requested artifact against the selected
// registration's effective game template and the panel-configured registry.
func ContentResolver(set registrySet) access.ContentResolver {
	h := registryHandler{reg: set}
	return func(ctx context.Context, s access.Server, provider, project, version, artifact string) (access.ContentFile, error) {
		var out access.ContentFile
		if provider == "" || !validProjectID(project) || !validProjectID(version) {
			return out, errNoRegistry
		}
		target := &modTarget{template: s.ContentTemplate(), server: s.Object}
		cfg, found := pickProvider(target.template, provider)
		if !found || !cfg.individualMods() || s.Object == nil {
			return out, errNoRegistry
		}
		p, configured := h.providerFor(ctx, cfg)
		if !configured {
			return out, errNoRegistry
		}
		loader, gv := entryLoaderGameVersion(serverVersionEntry(target.template, target.server))
		versions, err := p.Versions(ctx, project, registry.Filter{Loader: loader, GameVersion: gv})
		if err != nil {
			return out, err
		}
		v, ok := catalogVersion(versions, version)
		wantLoader, wantGV := publishedDimensions(provider, loader, gv)
		if !ok || !matchesRuntime(v, wantLoader, wantGV) {
			return out, errors.New("catalog version unavailable")
		}
		matches := 0
		for _, f := range v.Files {
			if f.DownloadURL == "" || f.Filename == "" || (artifact != "" && artifact != f.DownloadURL) || (artifact == "" && !f.Primary && len(v.Files) > 1) {
				continue
			}
			matches++
			out = access.ContentFile{URL: f.DownloadURL, Name: f.Filename, VersionName: v.VersionNumber, Loader: loader, GameVersion: gv}
		}
		if matches != 1 || !catalogDownload(target.template, out) {
			return access.ContentFile{}, errors.New("catalog artifact unavailable")
		}
		return out, nil
	}
}
