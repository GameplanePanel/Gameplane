//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"
)

type featureServersProject struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Provider string `json:"provider"`
}

type featureServersModFile struct {
	Filename     string `json:"filename"`
	DownloadURL  string `json:"downloadUrl"`
	Size         int64  `json:"size"`
	Primary      bool   `json:"primary"`
	RequiresAuth bool   `json:"requiresAuth"`
}

type featureServersVersion struct {
	ID    string                  `json:"id"`
	Files []featureServersModFile `json:"files"`
}

// featureServersMaxDownload keeps the public downloads small.
const featureServersMaxDownload = 8 << 20

func featureServersModsGame(t *testing.T, admin *APIClient, providers []any, allowedHosts ...any) string {
	t.Helper()
	name := featureServersStart(t, "mods", map[string]any{"capabilities": map[string]any{"mods": map[string]any{
		"path":     "mods",
		"registry": map[string]any{"providers": providers},
		"install":  map[string]any{"allowedHosts": allowedHosts, "maxSizeMB": int64(32)},
	}}}, nil)
	waitForMods(t, admin, name)
	return name
}

// errFeatureServersQuota: the registry says this address used up its requests.
var errFeatureServersQuota = errors.New("no requests left for this address")

// featureServersUpstream asks a public registry directly, so that its outage
// is not reported as a product failure.
func featureServersUpstream(t *testing.T, address string) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fmt.Errorf("build probe: %w", err)
	}
	req.Header.Set("User-Agent", "gameplane-e2e")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("reach registry: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return fmt.Errorf("read registry answer: %w", err)
	}
	if resp.StatusCode >= http.StatusBadRequest {
		// GitHub allows 60 requests an hour per address without a login, and
		// CI runners share addresses.
		if resp.Header.Get("X-RateLimit-Remaining") == "0" {
			return fmt.Errorf("registry answered %s: %w", resp.Status, errFeatureServersQuota)
		}
		return fmt.Errorf("registry answered %s", resp.Status)
	}
	return nil
}

// featureServersRegistry sends a request the panel serves from a public
// registry, retrying upstream failures.
func featureServersRegistry(t *testing.T, cli *APIClient, method, path string, body any, upstream string) []byte {
	t.Helper()
	for attempt := 1; ; attempt++ {
		status, data := featureServersDo(t, cli, method, path, body)
		if status == http.StatusOK {
			return data
		}
		if status == http.StatusBadGateway && attempt < 4 {
			select {
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			case <-time.After(time.Duration(attempt*5) * time.Second):
			}
			continue
		}
		err := featureServersUpstream(t, upstream)
		if errors.Is(err, errFeatureServersQuota) {
			t.Skipf("SKIPPED, not tested in this run: %s: %v (panel answered %d %s)", upstream, err, status, data)
		}
		if err != nil {
			t.Fatalf("REGISTRY DOWN, not a product failure: %s: %v (panel answered %d %s)", upstream, err, status, data)
		}
		t.Fatalf("PRODUCT FAILURE: %s %s answered %d %s while %s is up", method, path, status, data, upstream)
	}
}

func featureServersSearch(t *testing.T, cli *APIClient, server, provider, query, extra, upstream string) []featureServersProject {
	t.Helper()
	path := "/servers/" + server + "/mods/registry/search?sort=downloads&provider=" + provider + "&q=" + url.QueryEscape(query) + extra
	var projects []featureServersProject
	featureServersDecode(t, featureServersRegistry(t, cli, http.MethodGet, path, nil, upstream), &projects)
	if len(projects) == 0 {
		if err := featureServersUpstream(t, upstream); err != nil {
			t.Fatalf("REGISTRY DOWN, not a product failure: %s: %v", upstream, err)
		}
		t.Fatalf("PRODUCT FAILURE: %s search %q found nothing while %s is up", provider, query, upstream)
	}
	for _, p := range projects {
		if p.ID == "" || p.Title == "" || p.Provider != provider {
			t.Fatalf("%s search returned %+v", provider, p)
		}
	}
	return projects
}

func featureServersVersions(t *testing.T, cli *APIClient, server, provider, project, upstream string) []featureServersVersion {
	t.Helper()
	path := "/servers/" + server + "/mods/registry/projects/" + url.PathEscape(project) + "/versions?provider=" + provider
	var versions []featureServersVersion
	featureServersDecode(t, featureServersRegistry(t, cli, http.MethodGet, path, nil, upstream), &versions)
	return versions
}

// featureServersPick walks the search results for the first small file.
func featureServersPick(t *testing.T, cli *APIClient, server, provider, upstream string, projects []featureServersProject) (string, string, featureServersModFile) {
	t.Helper()
	for _, p := range projects[:min(len(projects), 10)] {
		for _, v := range featureServersVersions(t, cli, server, provider, p.ID, upstream) {
			for _, f := range v.Files {
				if v.ID != "" && f.DownloadURL != "" && f.Size < featureServersMaxDownload {
					return p.ID, v.ID, f
				}
			}
		}
	}
	t.Fatalf("%s: none of the first results has a version with a small file", provider)
	return "", "", featureServersModFile{}
}

func featureServersInstall(t *testing.T, cli *APIClient, server, provider, project, version, address string) {
	t.Helper()
	featureServersRegistry(t, cli, http.MethodPost, "/servers/"+server+"/mods/install", map[string]any{
		"url": address, "meta": map[string]any{"provider": provider, "projectId": project, "versionId": version},
	}, address)
}

func featureServersInstalled(t *testing.T, cli *APIClient, server, provider, version string) bool {
	t.Helper()
	return slices.ContainsFunc(listServerMods(t, cli, server), func(m modEntry) bool {
		return m.Meta != nil && m.Meta.Provider == provider && m.Meta.VersionID == version
	})
}

func TestFeatureServers_Registries(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersModsGame(t, admin, []any{
		map[string]any{"provider": "modrinth"},
		map[string]any{"provider": "thunderstore", "community": "content-warning", "modpacks": map[string]any{}},
		map[string]any{"provider": "hangar"},
		map[string]any{"provider": "factorio"},
		map[string]any{"provider": "spigot"},
		map[string]any{"provider": "github", "github": map[string]any{"owner": "ViaVersion", "repo": "ViaVersion"}},
		map[string]any{"provider": "umod"},
	}, "cdn.modrinth.com", "thunderstore.io", ".thunderstore.io", "hangarcdn.papermc.io", "umod.org",
		"github.com", ".githubusercontent.com", "mods.factorio.com")

	for _, tc := range []struct {
		claim, provider, query, upstream string
	}{
		{"Modrinth", "modrinth", "sodium", "https://api.modrinth.com/v2/search?query=sodium"},
		{"Thunderstore", "thunderstore", "", "https://thunderstore.io/c/content-warning/api/v1/package/"},
		{"Hangar", "hangar", "ViaVersion", "https://hangar.papermc.io/api/v1/projects?q=ViaVersion"},
		{"GitHub Releases", "github", "", "https://api.github.com/repos/ViaVersion/ViaVersion/releases"},
		{"uMod", "umod", "Vanish", "https://umod.org/plugins/search.json?query=Vanish"},
	} {
		t.Run(tc.claim+" search, versions and install", func(t *testing.T) {
			projects := featureServersSearch(t, admin, name, tc.provider, tc.query, "", tc.upstream)
			project, version, file := featureServersPick(t, admin, name, tc.provider, tc.upstream, projects)
			featureServersInstall(t, admin, name, tc.provider, project, version, file.DownloadURL)
			if !featureServersInstalled(t, admin, name, tc.provider, version) {
				t.Fatalf("%s %s %s is not listed: %+v", tc.provider, project, version, listServerMods(t, admin, name))
			}
		})
	}

	t.Run("SpigotMC search and versions", func(t *testing.T) {
		const upstream = "https://api.spiget.org/v2/search/resources/Vault"
		projects := featureServersSearch(t, admin, name, "spigot", "Vault", "", upstream)
		_, version, file := featureServersPick(t, admin, name, "spigot", upstream, projects)
		if version == "" || file.DownloadURL == "" {
			t.Fatalf("spigot version %q file %+v", version, file)
		}
	})

	t.Run("Factorio search and versions, install needs a login", func(t *testing.T) {
		const upstream = "https://mods.factorio.com/api/mods/flib/full"
		featureServersSearch(t, admin, name, "factorio", "flib", "", upstream)
		versions := featureServersVersions(t, admin, name, "factorio", "flib", upstream)
		if len(versions) == 0 || len(versions[0].Files) == 0 || !versions[0].Files[0].RequiresAuth {
			t.Fatalf("flib versions are not marked as needing a login: %+v", versions)
		}
		status, body := featureServersDo(t, admin, http.MethodPost, "/servers/"+name+"/mods/install", map[string]any{
			"url":  versions[0].Files[0].DownloadURL,
			"meta": map[string]any{"provider": "factorio", "projectId": "flib", "versionId": versions[0].ID},
		})
		if status < http.StatusBadRequest {
			t.Fatalf("install without a factorio.com login: %d %s", status, body)
		}
		if featureServersInstalled(t, admin, name, "factorio", versions[0].ID) {
			t.Fatal("a refused factorio download left a mod behind")
		}
	})
}

func TestFeatureServers_ModUpdates(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersModsGame(t, admin, []any{map[string]any{"provider": "modrinth"}}, "cdn.modrinth.com")
	const project = "mOgUt4GM" // Mod Menu
	const upstream = "https://api.modrinth.com/v2/project/mOgUt4GM/version"
	type update struct {
		InstalledVersionID string `json:"installedVersionId"`
		LatestVersionID    string `json:"latestVersionId"`
	}
	check := func(t *testing.T) []update {
		t.Helper()
		var result struct {
			Updates []update `json:"updates"`
			Errors  []struct {
				Name, Error string
			} `json:"errors"`
		}
		featureServersGet(t, admin, "/servers/"+name+"/mods/updates", &result)
		if len(result.Errors) != 0 {
			if err := featureServersUpstream(t, upstream); err != nil {
				t.Fatalf("REGISTRY DOWN, not a product failure: %v", err)
			}
			t.Fatalf("update check errors: %+v", result.Errors)
		}
		return result.Updates
	}

	versions := featureServersVersions(t, admin, name, "modrinth", project, upstream)
	if len(versions) < 2 || len(versions[0].Files) == 0 {
		t.Fatalf("Mod Menu has %d versions", len(versions))
	}
	latest := versions[0]
	primary := func(v featureServersVersion) featureServersModFile {
		for _, f := range v.Files {
			if f.Primary {
				return f
			}
		}
		return featureServersModFile{}
	}
	var older featureServersVersion
	for _, v := range versions[1:] {
		if f := primary(v); f.DownloadURL != "" && f.Filename != primary(latest).Filename && f.Size < featureServersMaxDownload {
			older = v
			break
		}
	}
	if older.ID == "" {
		t.Fatal("no older Mod Menu release to install")
	}

	t.Run("an outdated mod is reported, uploads are not", func(t *testing.T) {
		if got := check(t); len(got) != 0 {
			t.Fatalf("updates with nothing installed: %+v", got)
		}
		featureServersInstall(t, admin, name, "modrinth", project, older.ID, primary(older).DownloadURL)
		featureServersUploadMod(t, admin, name, "uploaded.bin")
		if mods := listServerMods(t, admin, name); len(mods) != 2 {
			t.Fatalf("installed mods: %+v", mods)
		}
		got := check(t)
		if len(got) != 1 || got[0].InstalledVersionID != older.ID || got[0].LatestVersionID != latest.ID {
			t.Fatalf("updates = %+v, want %s -> %s", got, older.ID, latest.ID)
		}
	})

	t.Run("an upgraded mod has no update", func(t *testing.T) {
		featureServersRegistry(t, admin, http.MethodPost, "/servers/"+name+"/mods/install", map[string]any{
			"url": primary(latest).DownloadURL, "replaces": primary(older).Filename,
			"meta": map[string]any{"provider": "modrinth", "projectId": project, "versionId": latest.ID},
		}, primary(latest).DownloadURL)
		if !featureServersInstalled(t, admin, name, "modrinth", latest.ID) {
			t.Fatal("latest release is not installed")
		}
		if got := check(t); len(got) != 0 {
			t.Fatalf("updates after the upgrade: %+v", got)
		}
	})
}

func TestFeatureServers_Modpack(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureServersModsGame(t, admin, []any{
		map[string]any{"provider": "thunderstore", "community": "content-warning", "modpacks": map[string]any{}},
	}, "thunderstore.io", ".thunderstore.io")
	const upstream = "https://thunderstore.io/c/content-warning/api/v1/package/"

	t.Run("a deps-mode modpack installs its dependencies", func(t *testing.T) {
		packs := featureServersSearch(t, admin, name, "thunderstore", "", "&type=modpack", upstream)
		var project string
		var files []featureServersModFile
		for _, pack := range packs {
			var deps []featureServersModFile
			path := "/servers/" + name + "/mods/registry/projects/" + url.PathEscape(pack.ID) + "/modpack?provider=thunderstore"
			featureServersDecode(t, featureServersRegistry(t, admin, http.MethodGet, path, nil, upstream), &deps)
			var total int64
			for _, f := range deps {
				total += f.Size
			}
			if len(deps) >= 2 && len(deps) <= 5 && total < featureServersMaxDownload {
				project, files = pack.ID, deps
				break
			}
		}
		if project == "" {
			t.Fatalf("none of %d modpacks is small enough to install", len(packs))
		}
		// The dashboard installs each file by its address.
		for _, f := range files {
			featureServersRegistry(t, admin, http.MethodPost, "/servers/"+name+"/mods/install",
				map[string]any{"url": f.DownloadURL, "name": f.Filename}, f.DownloadURL)
		}
		mods := listServerMods(t, admin, name)
		for _, f := range files {
			if !slices.ContainsFunc(mods, func(m modEntry) bool { return m.Name == f.Filename }) {
				t.Errorf("%s of %s is not listed: %+v", f.Filename, project, mods)
			}
		}
	})
}
