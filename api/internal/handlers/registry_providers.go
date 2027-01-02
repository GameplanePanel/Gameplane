package handlers

import (
	"encoding/json"
	"math"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/registry"
)

func (prov providerCfg) config() registry.Config {
	return registry.Config{
		Provider:         prov.provider,
		Community:        prov.community,
		SteamAppID:       prov.steamAppID,
		CurseForgeGameID: prov.curseforgeGameID,
		GitHubOwner:      prov.githubOwner,
		GitHubRepo:       prov.githubRepo,
	}
}

type providerCfg struct {
	provider         string
	community        string
	steamAppID       int32
	curseforgeGameID int32
	githubOwner      string
	githubRepo       string
	modpacksOnly     bool
	modpacks         *modpackCfg
}

type modpackCfg struct {
	refEnv            string
	versionEnv        string
	apiKeyEnv         string
	needsKeyImageTags []string
	missingFilesPath  string
	adoptVersionFile  *adoptFileCfg
	env               []envKV
}

// adoptFileCfg mirrors ModpackSpec.adoptVersionFile: a JSON file below the data
// mount and the top-level field of it that holds the installed version.
type adoptFileCfg struct {
	path  string
	field string
}

// registryProviders reads capabilities.mods.registry.providers[].
func registryProviders(tmpl *unstructured.Unstructured) []providerCfg {
	if tmpl == nil {
		return nil
	}
	list, found, err := unstructured.NestedSlice(tmpl.Object, "spec", "capabilities", "mods", "registry", "providers")
	if !found || err != nil {
		return nil
	}
	out := make([]providerCfg, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, raw := range list {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["provider"].(string)
		if name == "" {
			continue
		}
		if seen[name] {
			return nil
		}
		seen[name] = true
		cfg := providerCfg{provider: name}
		cfg.community, _ = m["community"].(string)
		cfg.steamAppID = nestedInt32(m["steamAppID"])
		cfg.curseforgeGameID = nestedInt32(m["curseforgeGameID"])
		cfg.modpacksOnly, _ = m["modpacksOnly"].(bool)
		if gh, ok := m["github"].(map[string]any); ok {
			cfg.githubOwner, _ = gh["owner"].(string)
			cfg.githubRepo, _ = gh["repo"].(string)
		}
		if mp, ok := m["modpacks"].(map[string]any); ok {
			mc := &modpackCfg{}
			mc.refEnv, _ = mp["refEnv"].(string)
			mc.versionEnv, _ = mp["versionEnv"].(string)
			mc.apiKeyEnv, _ = mp["apiKeyEnv"].(string)
			mc.missingFilesPath, _ = mp["missingFilesPath"].(string)
			if tags, ok := mp["needsKeyImageTags"].([]any); ok {
				for _, t := range tags {
					if s, ok := t.(string); ok && s != "" {
						mc.needsKeyImageTags = append(mc.needsKeyImageTags, s)
					}
				}
			}
			if af, ok := mp["adoptVersionFile"].(map[string]any); ok {
				p, _ := af["path"].(string)
				f, _ := af["field"].(string)
				if p != "" && f != "" {
					mc.adoptVersionFile = &adoptFileCfg{path: p, field: f}
				}
			}
			if envs, ok := mp["env"].([]any); ok {
				for _, e := range envs {
					if em, ok := e.(map[string]any); ok {
						n, _ := em["name"].(string)
						v, _ := em["value"].(string)
						if n != "" {
							mc.env = append(mc.env, envKV{Name: n, Value: v})
						}
					}
				}
			}
			cfg.modpacks = mc
		}
		out = append(out, cfg)
	}
	return out
}

// nestedInt32 reads a numeric field out of an unstructured map[string]any.
// The dynamic client's JSON decode represents whole numbers as int64 or
// json.Number depending on path, and a hand-built test fixture might use a
// plain int/float64 — so every shape apimachinery is documented to produce
// is handled rather than assuming one.
func nestedInt32(v any) int32 {
	switch n := v.(type) {
	case int64:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n)
		}
	case int32:
		return n
	case int:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n)
		}
	case float64:
		if n >= math.MinInt32 && n <= math.MaxInt32 && math.Trunc(n) == n {
			return int32(n)
		}
	case json.Number:
		if i, err := n.Int64(); err == nil && i >= math.MinInt32 && i <= math.MaxInt32 {
			return int32(i)
		}
	}
	return 0
}

// pickProvider returns the named provider's config, or the first declared
// when name is empty. ok is false when the template declares none.
func pickProvider(tmpl *unstructured.Unstructured, name string) (providerCfg, bool) {
	providers := registryProviders(tmpl)
	if len(providers) == 0 {
		return providerCfg{}, false
	}
	if name == "" {
		return providers[0], true
	}
	for _, p := range providers {
		if p.provider == name {
			return p, true
		}
	}
	return providerCfg{}, false
}

// activeVersionEntry mirrors the operator's version selection (and the web's
// activeVersion): the entry whose id matches the server's selection, else the
// default entry, else the first. Nil when the template has no versions.
func activeVersionEntry(tmpl *unstructured.Unstructured, selected string) map[string]any {
	if tmpl == nil {
		return nil
	}
	versions, found, err := unstructured.NestedSlice(tmpl.Object, "spec", "versions")
	if !found || err != nil {
		return nil
	}
	var first, def map[string]any
	for _, raw := range versions {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if first == nil {
			first = m
		}
		if id, _ := m["id"].(string); selected != "" && id == selected {
			return m
		}
		if d, _ := m["default"].(bool); d && def == nil {
			def = m
		}
	}
	if def != nil {
		return def
	}
	return first
}

// entryLoaderGameVersion returns an entry's loader id and clean game-version
// token (serverVersionEntry). Both may be empty, also for a nil entry.
func entryLoaderGameVersion(m map[string]any) (loader, gameVersion string) {
	if m == nil {
		return "", ""
	}
	return loaderGameVersion(m)
}

func loaderGameVersion(m map[string]any) (loader, gameVersion string) {
	loader, _ = m["loader"].(string)
	gameVersion, _ = m["gameVersion"].(string)
	return loader, gameVersion
}
