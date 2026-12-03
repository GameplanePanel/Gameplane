package handlers

import (
	"context"
	"errors"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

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
		p, loader, gv, err := h.resolve(ctx, target, provider)
		if err != nil {
			return out, err
		}
		versions, err := p.Versions(ctx, project, registry.Filter{Loader: loader, GameVersion: gv})
		if err != nil {
			return out, err
		}
		matches := 0
		for _, v := range versions {
			if v.ID != version {
				continue
			}
			for _, f := range v.Files {
				if f.DownloadURL == "" || f.Filename == "" || (artifact != "" && artifact != f.DownloadURL) || (artifact == "" && !f.Primary && len(v.Files) > 1) {
					continue
				}
				matches++
				out = access.ContentFile{URL: f.DownloadURL, Name: f.Filename, VersionName: v.VersionNumber, Loader: loader, GameVersion: gv}
			}
		}
		if matches != 1 {
			return access.ContentFile{}, errors.New("catalog artifact unavailable")
		}
		return out, nil
	}
}
