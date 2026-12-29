package handlers

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/gameversion"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Spec 035 FR-014 ("All loaders"): a modpack browse can list every pack
// version and name the template version each one runs on, and an install can
// switch the server to that template version in the same write as the pack.

// errServerVersionMismatch means the POST serverVersion cannot run the chosen
// pack version (unknown or moving entry, or the pack has no such version for
// that entry). Mapped to server.modpack.server_version_mismatch (400).
var errServerVersionMismatch = errors.New("the chosen pack version does not run on that server version")

// allLoadersRequested reports whether the request asked for the "All loaders"
// modpack browse (?allLoaders=true). It only has an effect with type=modpack.
func allLoadersRequested(req *http.Request) bool {
	return req.URL.Query().Get("allLoaders") == "true"
}

// currentServerVersionID is the server's selected template version id; when the
// server selects none, the default entry the operator would run.
// A server on a custom version (spec 050) returns its "<version>+<loader>" id.
func currentServerVersionID(target *modTarget) string {
	if sel, ok := customVersionSelection(target.server); ok {
		return gameversion.ID(sel)
	}
	if selected, _, _ := unstructured.NestedString(target.server.Object, "spec", "version"); selected != "" {
		return selected
	}
	return entryID(activeVersionEntry(target.template, ""))
}

// Catalog and custom version switches use the same field permission on
// browse, preview, submission and each write attempt.
func canSelectPackVersion(r *http.Request, b access.Binding, id string) bool {
	const action = "settings.version.edit"
	selection := b.Server.Request(action, sa.Selector{Field: "version"}, access.Projection(action))
	return settingDecision(r, b, selection, id).Status == access.Permitted
}

func packVersionSelection(r *http.Request, target *modTarget, body modpackInstallBody) (map[string]any, *string, messages.ID) {
	const forbidden = "server.modpack.server_version_forbidden"
	const mismatch = "server.modpack.server_version_mismatch"
	b, ok := access.ServerFrom(r.Context())
	if !ok {
		return nil, nil, forbidden
	}
	id := body.ServerVersion
	if custom := body.CustomVersion; custom != nil {
		if id != "" {
			return nil, nil, "server.modpack.server_version_both_set"
		}
		id = gameversion.ID(gameversion.Selection{Version: custom.Version, Loader: custom.Loader})
	} else if strings.Contains(id, "+") {
		return nil, nil, mismatch
	}
	if id != "" && !b.CanViewVersion(r.Context()) {
		return nil, nil, forbidden
	}
	if id == "" || id == currentServerVersionID(target) {
		return serverVersionEntry(target.template, target.server), nil, ""
	}
	// Avoid answering questions about the template catalog for someone
	// who may only manage packs for the current version.
	if !describeSetting(r, b, "version", "version", false).Editable {
		return nil, nil, forbidden
	}
	entry, valid := b.Server.VersionSelection(id)
	loader, version := loaderGameVersion(entry)
	if !valid || loader == "" || version == "" || body.Version == "" {
		return nil, nil, mismatch
	}
	if !canSelectPackVersion(r, b, id) {
		return nil, nil, forbidden
	}
	return entry, &id, ""
}

// matchServerVersions keeps the pack versions that some template version entry
// can run, and names that entry on each kept version. An entry fits a version
// when its loader is one of the version's loaders (case-insensitive) and its
// gameVersion is one of the version's game versions; moving entries without a
// gameVersion never fit. The server's current entry wins when it fits, else the
// first fitting entry in template order. A version no entry fits runs on the
// closest entry instead (closestEntry): same loader, same image as the
// template uses for that game version. Versions with neither are dropped.
func matchServerVersions(tmpl *unstructured.Unstructured, selected string, versions []registry.Version) []registry.Version {
	return matchServerVersionsAllowed(tmpl, selected, versions, nil)
}

// matchServerVersionsAllowed is matchServerVersions limited to the entries
// allowed accepts (nil allows all). A disallowed entry is never named, and the
// server's current entry is preferred only when it is allowed.
func matchServerVersionsAllowed(tmpl *unstructured.Unstructured, selected string, versions []registry.Version, allowed func(map[string]any) bool) []registry.Version {
	return matchServerVersionsFrom(tmpl, activeVersionEntry(tmpl, selected), versions, allowed)
}

// matchServerVersionsFrom is matchServerVersionsAllowed for a server whose
// current entry is current (a catalog or custom entry, serverVersionEntry).
// A pack version no catalog entry can run, exactly or as the closest entry,
// runs as a custom version when the template's rule accepts one of its game
// versions with one of its loaders (spec 050 FR-007); the row then names
// that custom version instead of a catalog id.
func matchServerVersionsFrom(tmpl *unstructured.Unstructured, current map[string]any, versions []registry.Version, allowed func(map[string]any) bool) []registry.Version {
	permitted := func(e map[string]any) bool { return allowed == nil || allowed(e) }
	entries := templateVersionEntries(tmpl)
	if current != nil && !permitted(current) {
		current = nil
	}
	out := make([]registry.Version, 0, len(versions))
	for _, v := range versions {
		entry := current
		if entry == nil || !entryFits(entry, v) {
			entry = nil
			for _, e := range entries {
				if permitted(e) && entryFits(e, v) {
					entry = e
					break
				}
			}
		}
		if entry == nil {
			entry = closestEntry(tmpl, current, v, permitted)
		}
		if entry == nil {
			entry = customTargetFor(tmpl, v, permitted)
		}
		// A game without loaders and game versions (CS2) has nothing to
		// match: its packs run on the version the server has.
		if entry == nil && nothingToMatch(current, v) {
			entry = current
		}
		if entry == nil {
			continue
		}
		v.ServerVersionName, _ = entry["displayName"].(string)
		if isCustomEntry(entry) {
			loader, gameVersion := loaderGameVersion(entry)
			v.CustomVersion = &registry.CustomVersion{Version: gameVersion, Loader: loader}
		} else {
			v.ServerVersion, _ = entry["id"].(string)
		}
		out = append(out, v)
	}
	return out
}

// nothingToMatch reports whether neither the entry nor the pack version names
// a loader or a game version. An untagged pack version never runs on an entry
// that has one, and a tagged one never runs on an entry without.
func nothingToMatch(entry map[string]any, v registry.Version) bool {
	loader, gameVersion := loaderGameVersion(entry)
	return entry != nil && loader == "" && gameVersion == "" && len(v.Loaders) == 0 && len(v.GameVersions) == 0
}

// entryFits reports whether a template version entry can run a pack version.
func entryFits(entry map[string]any, v registry.Version) bool {
	loader, gameVersion := loaderGameVersion(entry)
	if loader == "" || gameVersion == "" {
		return false
	}
	return loaderRuns(loader, v) && slices.Contains(v.GameVersions, gameVersion)
}

// loaderRuns reports whether loader is one of the pack version's loaders
// (case-insensitive).
func loaderRuns(loader string, v registry.Version) bool {
	return loader != "" && slices.ContainsFunc(v.Loaders, func(l string) bool { return strings.EqualFold(l, loader) })
}

// FR-014 closest entry: with "All loaders" on, a pack version built for a
// Minecraft version the template has no entry for (1.19.2, 1.12.2, 1.7.10)
// still runs when an entry with the same loader runs on the image (Java
// runtime) that Minecraft version needs. The pack then installs its own
// Minecraft and loader versions: the image's pack modes (Modrinth with a
// pinned version id, AUTO_CURSEFORGE, FTBA) read them from the pack, not from
// the entry's VERSION.
//
// The image a Minecraft version needs is the image of the template's lowest
// fixed entry at or above that version, of any loader; above the newest entry,
// the newest entry's image. Templates list the last release of each Java line
// (1.16.5 on Java 8, 1.20.4 on Java 17, 1.21.11 on Java 21), so a version
// between two lines needs the newer one, as 1.17 (Java 16+) and 1.20.5
// (Java 21) do.

// fixedEntry is a template version entry with a numeric gameVersion.
type fixedEntry struct {
	entry   map[string]any
	version []int
}

// parseGameVersion parses a release version such as "1.19.2" or "26.1" into
// its numbers. ok is false for anything else (snapshots, pre-releases, the
// loader and side tags CurseForge lists among game versions).
func parseGameVersion(s string) (parts []int, ok bool) {
	if s == "" {
		return nil, false
	}
	for _, p := range strings.Split(s, ".") {
		if p == "" || len(p) > 6 {
			return nil, false
		}
		n := 0
		for _, c := range p {
			if c < '0' || c > '9' {
				return nil, false
			}
			n = n*10 + int(c-'0')
		}
		parts = append(parts, n)
	}
	return parts, true
}

// fixedVersionEntries returns the template entries whose gameVersion parses,
// in template order.
func fixedVersionEntries(tmpl *unstructured.Unstructured) []fixedEntry {
	var out []fixedEntry
	for _, e := range templateVersionEntries(tmpl) {
		_, gameVersion := loaderGameVersion(e)
		if parts, ok := parseGameVersion(gameVersion); ok {
			out = append(out, fixedEntry{entry: e, version: parts})
		}
	}
	return out
}

// entryRuntime is the image an entry runs, without its digest: the entry's
// image, else the template's.
func entryRuntime(tmpl *unstructured.Unstructured, entry map[string]any) string {
	image, _ := entry["image"].(string)
	if image == "" && tmpl != nil {
		image, _, _ = unstructured.NestedString(tmpl.Object, "spec", "image")
	}
	if i := strings.IndexByte(image, '@'); i >= 0 {
		image = image[:i]
	}
	return image
}

// runtimesFor returns the images a pack built for game version want needs:
// those of the lowest fixed entries at or above want, else of the highest.
func runtimesFor(tmpl *unstructured.Unstructured, fixed []fixedEntry, want []int) map[string]bool {
	var bound []int
	for _, f := range fixed {
		if slices.Compare(f.version, want) >= 0 && (bound == nil || slices.Compare(f.version, bound) < 0) {
			bound = f.version
		}
	}
	if bound == nil {
		for _, f := range fixed {
			if bound == nil || slices.Compare(f.version, bound) > 0 {
				bound = f.version
			}
		}
	}
	out := map[string]bool{}
	for _, f := range fixed {
		if bound != nil && slices.Compare(f.version, bound) == 0 {
			out[entryRuntime(tmpl, f.entry)] = true
		}
	}
	return out
}

// closestCandidates returns the fixed entries permitted accepts that can run
// pack version v built for game version want: same loader, needed image.
func closestCandidates(tmpl *unstructured.Unstructured, fixed []fixedEntry, v registry.Version, want []int, permitted func(map[string]any) bool) []fixedEntry {
	runtimes := runtimesFor(tmpl, fixed, want)
	var out []fixedEntry
	for _, f := range fixed {
		loader, _ := loaderGameVersion(f.entry)
		if permitted(f.entry) && loaderRuns(loader, v) && runtimes[entryRuntime(tmpl, f.entry)] {
			out = append(out, f)
		}
	}
	return out
}

// closestEntry names the entry a pack version no entry fits runs on, or nil:
// the server's current entry when it is a candidate for any of the version's
// game versions (no needless switch), else, for the first game version with
// candidates, the lowest candidate at or above it, else the highest below it.
func closestEntry(tmpl *unstructured.Unstructured, current map[string]any, v registry.Version, permitted func(map[string]any) bool) map[string]any {
	fixed := fixedVersionEntries(tmpl)
	type option struct {
		want       []int
		candidates []fixedEntry
	}
	var options []option
	for _, gv := range v.GameVersions {
		want, ok := parseGameVersion(gv)
		if !ok {
			continue
		}
		candidates := closestCandidates(tmpl, fixed, v, want, permitted)
		if len(candidates) == 0 {
			continue
		}
		if current != nil && slices.ContainsFunc(candidates, func(c fixedEntry) bool { return entryID(c.entry) == entryID(current) }) {
			return current
		}
		options = append(options, option{want: want, candidates: candidates})
	}
	if len(options) == 0 {
		return nil
	}
	first := options[0]
	var above, below *fixedEntry
	for i := range first.candidates {
		c := &first.candidates[i]
		if slices.Compare(c.version, first.want) >= 0 {
			if above == nil || slices.Compare(c.version, above.version) < 0 {
				above = c
			}
		} else if below == nil || slices.Compare(c.version, below.version) > 0 {
			below = c
		}
	}
	if above != nil {
		return above.entry
	}
	return below.entry
}

// entryRunsClosest reports whether entry can run pack version v as its
// closest entry: same loader, and the image one of v's game versions needs.
func entryRunsClosest(tmpl *unstructured.Unstructured, entry map[string]any, v registry.Version) bool {
	fixed := fixedVersionEntries(tmpl)
	id := entryID(entry)
	for _, gv := range v.GameVersions {
		want, ok := parseGameVersion(gv)
		if !ok {
			continue
		}
		candidates := closestCandidates(tmpl, fixed, v, want, func(map[string]any) bool { return true })
		if slices.ContainsFunc(candidates, func(c fixedEntry) bool { return entryID(c.entry) == id }) {
			return true
		}
	}
	return false
}

// templateVersionEntries returns the template's spec.versions maps in order.
func templateVersionEntries(tmpl *unstructured.Unstructured) []map[string]any {
	if tmpl == nil {
		return nil
	}
	raw, found, err := unstructured.NestedSlice(tmpl.Object, "spec", "versions")
	if !found || err != nil {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// entryID returns a template version entry's id, "" for nil.
func entryID(entry map[string]any) string {
	id, _ := entry["id"].(string)
	return id
}
