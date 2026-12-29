package access

import (
	"context"
	"strings"

	"github.com/GameplanePanel/gameplane/gameversion"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ImageTag returns the tag of an image reference: the part after the last ":"
// of the last path element and before "@digest". "" when there is no tag.
func ImageTag(image string) string {
	if i := strings.IndexByte(image, '@'); i >= 0 {
		image = image[:i]
	}
	slash := strings.LastIndexByte(image, '/')
	colon := strings.LastIndexByte(image, ':')
	if colon > slash {
		return image[colon+1:]
	}
	return ""
}

// CanViewVersion also applies to indirect descriptions of the selected
// version, such as a pack's "runs on" entry.
func (b Binding) CanViewVersion(ctx context.Context) bool {
	const view = "settings.version.view"
	req := b.Server.Request(view, sa.Selector{Field: "version"}, Projection(view))
	return b.Snapshot.Decide(req, b.Server.Gates(ctx)).Status == Permitted
}

// CatalogSelectionAllowed checks an explicit spec.version before provisioning.
// The operator ignores that field when the template declares no catalog.
// Resolve custom selections separately to keep their specific error messages.
func CatalogSelectionAllowed(tmpl, desired *unstructured.Unstructured) bool {
	id, _, err := unstructured.NestedString(desired.Object, "spec", "version")
	if err != nil || strings.Contains(id, "+") {
		return false
	}
	if id == "" {
		return true
	}
	spec, ok := tmpl.Object["spec"].(map[string]any)
	_, valid := versionEntry(spec, id)
	return ok && valid
}

// VersionChoices exposes the metadata needed to select a game version.
// Only a tag is displayed for an image range. The registry, digest and
// environment variables remain part of the operator's configuration.
func VersionChoices(spec map[string]any) map[string]any {
	out := map[string]any{}
	versions := displayVersions(spec)
	if len(versions) > 0 {
		out["versions"] = versions
	}
	rule, err := CustomVersionRule(spec)
	if err != nil || rule == nil || gameversion.CheckRule(*rule) != nil {
		return out
	}
	source, _ := spec["customVersion"].(map[string]any)
	choice := displayFields(source, "displayName", "placeholder")
	choice["selectionOnly"] = true
	choice["pattern"] = rule.Pattern
	loaders := make([]any, 0, len(rule.Loaders))
	for _, l := range rule.Loaders {
		loaders = append(loaders, map[string]any{"loader": l.Name, "displayName": l.DisplayName})
	}
	choice["loaders"] = loaders
	choice["images"] = displayRanges(rule.Images)
	if len(rule.SnapshotImages) > 0 {
		choice["snapshotImages"] = displayRanges(rule.SnapshotImages)
	}
	out["customVersion"] = choice
	return out
}

// VersionChoices returns the safe version picker metadata for this server's effective template.
func (s Server) VersionChoices() map[string]any { return VersionChoices(s.templateSpec) }

func displayVersions(spec map[string]any) []any {
	versions, _, _ := unstructured.NestedSlice(spec, "versions")
	view := make([]any, 0, len(versions))
	for _, raw := range versions {
		version, _ := raw.(map[string]any)
		view = append(view, displayFields(version, "id", "displayName", "loader", "gameVersion", "default"))
	}
	return view
}

func displayRanges(ranges []gameversion.ImageRange) []any {
	out := make([]any, 0, len(ranges))
	for _, r := range ranges {
		item := map[string]any{"runtimeTag": ImageTag(r.Image)}
		if r.Below != "" {
			item["below"] = r.Below
		}
		out = append(out, item)
	}
	return out
}
