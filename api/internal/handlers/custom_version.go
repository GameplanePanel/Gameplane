package handlers

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/registry"
	"github.com/GameplanePanel/gameplane/gameversion"
)

// errCustomVersionTemplateUnavailable means the server's template could not
// be read to check a custom version; written as 503.
var errCustomVersionTemplateUnavailable = errors.New("the server's game template could not be read to check the custom version")

// templateCustomVersionRule decodes a template's spec.customVersion into the
// shared resolver's rule, or nil when the template has none.
func templateCustomVersionRule(tmpl *unstructured.Unstructured) (*gameversion.Rule, error) {
	if tmpl == nil {
		return nil, nil
	}
	spec, ok := tmpl.Object["spec"].(map[string]any)
	if !ok {
		return nil, gameversion.ErrInvalidRule
	}
	return access.CustomVersionRule(spec)
}

// customVersionSelection reads spec.customVersion of a GameServer.
func customVersionSelection(obj *unstructured.Unstructured) (gameversion.Selection, bool) {
	if obj == nil {
		return gameversion.Selection{}, false
	}
	cv, found, err := unstructured.NestedMap(obj.Object, "spec", "customVersion")
	if err != nil || !found || cv == nil {
		return gameversion.Selection{}, false
	}
	version, _ := cv["version"].(string)
	loader, _ := cv["loader"].(string)
	return gameversion.Selection{Version: version, Loader: loader}, true
}

// resolveCustomVersionError maps a gameversion error to its 400 message.
func resolveCustomVersionError(err error, sel gameversion.Selection) error {
	switch {
	case errors.Is(err, gameversion.ErrPattern):
		return messages.New("server.custom_version.invalid", map[string]any{"version": sel.Version})
	case errors.Is(err, gameversion.ErrLoader):
		return messages.New("server.custom_version.unknown_loader", map[string]any{"loader": sel.Loader})
	case errors.Is(err, gameversion.ErrNoImage):
		return messages.New("server.custom_version.no_image", map[string]any{"version": sel.Version})
	default: // ErrNotSupported, ErrInvalidRule
		return messages.New("server.custom_version.not_supported", nil)
	}
}

// validateCustomVersion checks spec.customVersion of a GameServer write
// against the server's template (spec 050): never together with
// spec.version, and accepted by the template's customVersion rule. An
// unchanged selection is not checked again. Changing it needs nothing
// beyond the write permission that changing spec.version needs.
func validateCustomVersion(ctx context.Context, k *kube.Client, desired, live *unstructured.Unstructured) error {
	if _, found, err := unstructured.NestedFieldNoCopy(desired.Object, "spec", "customVersion"); err == nil && !found {
		return nil
	}
	if v, _, _ := unstructured.NestedString(desired.Object, "spec", "version"); v != "" {
		return messages.New("server.custom_version.both_set", nil)
	}
	sel, set := customVersionSelection(desired)
	id, valid := access.SelectedVersion(desired)
	if !set || !valid {
		return resolveCustomVersionError(gameversion.ErrPattern, sel)
	}
	if prev, ok := access.SelectedVersion(live); ok && prev == id &&
		strAt(live, "spec", "templateRef", "name") == strAt(desired, "spec", "templateRef", "name") {
		return nil
	}
	base := desired
	if live != nil && strAt(live, "spec", "templateRef", "name") == strAt(desired, "spec", "templateRef", "name") {
		base = live
	}
	tmpl, err := k.EffectiveGameTemplate(ctx, base)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return messages.New("server.custom_version.not_supported", nil)
		}
		return fmt.Errorf("%w: %w", errCustomVersionTemplateUnavailable, err)
	}
	rule, err := templateCustomVersionRule(tmpl)
	if err != nil {
		return messages.New("server.custom_version.not_supported", nil)
	}
	if _, err := gameversion.Resolve(rule, sel); err != nil {
		return resolveCustomVersionError(err, sel)
	}
	return nil
}

// customEntryMap is a resolved custom version as a template version entry
// map, so the registry code that reads entries (loader, gameVersion, image,
// id, displayName) handles it like a catalog entry. "custom" marks it.
func customEntryMap(sel gameversion.Selection, e *gameversion.Entry) map[string]any {
	m := map[string]any{
		"id":          gameversion.ID(sel),
		"displayName": sel.Version,
		"loader":      sel.Loader,
		"gameVersion": sel.Version,
		"custom":      true,
	}
	if e != nil {
		m["image"] = e.Image
		m["displayName"] = e.Version + " · " + e.LoaderDisplayName
	}
	return m
}

// isCustomEntry reports whether an entry map is a custom version.
func isCustomEntry(entry map[string]any) bool {
	custom, _ := entry["custom"].(bool)
	return custom
}

// serverVersionEntry is the version entry a server runs: its custom version
// (spec 050) when spec.customVersion is set, else the catalog entry named by
// spec.version, else the template default. A custom selection the rule no
// longer accepts still returns its loader and game version (the operator
// fails such a server), without an image.
func serverVersionEntry(tmpl, server *unstructured.Unstructured) map[string]any {
	if sel, ok := customVersionSelection(server); ok {
		rule, err := templateCustomVersionRule(tmpl)
		if err == nil {
			if e, err := gameversion.Resolve(rule, sel); err == nil {
				return customEntryMap(sel, &e)
			}
		}
		return customEntryMap(sel, nil)
	}
	var selected string
	if server != nil {
		selected, _, _ = unstructured.NestedString(server.Object, "spec", "version")
	}
	return activeVersionEntry(tmpl, selected)
}

// customTargetFor returns the custom version entry that can run pack version
// v (spec 050 FR-007), or nil: the first of v's game versions, with one of
// v's loaders the template's rule offers, that the rule accepts and an image
// covers. permitted filters the entries (for the key check).
func customTargetFor(tmpl *unstructured.Unstructured, v registry.Version, permitted func(map[string]any) bool) map[string]any {
	rule, err := templateCustomVersionRule(tmpl)
	if err != nil || rule == nil {
		return nil
	}
	for _, gv := range v.GameVersions {
		for _, l := range rule.Loaders {
			if !loaderRuns(l.Name, v) {
				continue
			}
			sel := gameversion.Selection{Version: gv, Loader: l.Name}
			e, err := gameversion.Resolve(rule, sel)
			if err != nil {
				continue
			}
			entry := customEntryMap(sel, &e)
			if permitted(entry) {
				return entry
			}
		}
	}
	return nil
}
