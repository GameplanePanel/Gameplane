package access

import (
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/gameversion"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// customVersionRuleJSON is GameTemplate.spec.customVersion as JSON.
type customVersionRuleJSON struct {
	Pattern    string `json:"pattern"`
	VersionEnv string `json:"versionEnv"`
	Loaders    []struct {
		Loader      string `json:"loader"`
		DisplayName string `json:"displayName"`
	} `json:"loaders"`
	Images         []customVersionImageJSON `json:"images"`
	SnapshotImages []customVersionImageJSON `json:"snapshotImages"`
}

type customVersionImageJSON struct {
	Below string `json:"below"`
	Image string `json:"image"`
}

// CustomVersionRule decodes the effective template's typed version rule.
// The variable receiving a user selection must be safe on that template.
func CustomVersionRule(spec map[string]any) (*gameversion.Rule, error) {
	raw := spec["customVersion"]
	if raw == nil {
		return nil, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("encode template customVersion: %w", err)
	}
	var in customVersionRuleJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("decode template customVersion: %w", err)
	}
	if !sa.VersionEnvironmentAllowed(spec, in.VersionEnv) {
		return nil, fmt.Errorf("%w: unavailable version environment variable", gameversion.ErrInvalidRule)
	}
	rule := &gameversion.Rule{Pattern: in.Pattern, VersionEnv: in.VersionEnv}
	for _, l := range in.Loaders {
		rule.Loaders = append(rule.Loaders, gameversion.Loader{Name: l.Loader, DisplayName: l.DisplayName})
	}
	for _, im := range in.Images {
		rule.Images = append(rule.Images, gameversion.ImageRange(im))
	}
	for _, im := range in.SnapshotImages {
		rule.SnapshotImages = append(rule.SnapshotImages, gameversion.ImageRange(im))
	}
	return rule, nil
}

// SelectedVersion returns the typed Settings value for either CRD field.
// A plus is outside the catalog ID, game version and loader alphabets.
// Never interpret a forged catalog ID as a valid custom selection.
func SelectedVersion(obj *unstructured.Unstructured) (string, bool) {
	if obj == nil {
		return "", false
	}
	id, _, err := unstructured.NestedString(obj.Object, "spec", "version")
	if err != nil || strings.Contains(id, "+") {
		return "", false
	}
	raw, found, err := unstructured.NestedFieldNoCopy(obj.Object, "spec", "customVersion")
	if err != nil || !found {
		return id, err == nil
	}
	cv, ok := raw.(map[string]any)
	if !ok || len(cv) != 2 || id != "" {
		return "", false
	}
	version, _ := cv["version"].(string)
	loader, _ := cv["loader"].(string)
	if version == "" || loader == "" || strings.Contains(version, "+") || strings.Contains(loader, "+") {
		return "", false
	}
	return gameversion.ID(gameversion.Selection{Version: version, Loader: loader}), true
}

// Resolve the same loader and image for template approvals, settings and
// content authorization. A removed or invalid rule cannot fall back to
// the template's catalog default.
func customEntry(spec map[string]any, version, loader string) (map[string]any, bool) {
	rule, err := CustomVersionRule(spec)
	if err != nil {
		return nil, false
	}
	entry, err := gameversion.Resolve(rule, gameversion.Selection{Version: version, Loader: loader})
	if err != nil {
		return nil, false
	}
	return map[string]any{
		"id": entry.ID, "gameVersion": entry.Version, "loader": entry.Loader, "image": entry.Image, "custom": true,
		"displayName": entry.Version + " · " + entry.LoaderDisplayName,
	}, true
}

func runtimeVersion(obj *unstructured.Unstructured, spec map[string]any) (map[string]any, bool) {
	selected, valid := SelectedVersion(obj)
	if !valid {
		return nil, false
	}
	return versionEntry(spec, selected)
}
