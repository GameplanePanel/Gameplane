package access

import (
	"context"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// The catalog supplies the same views on every installation. A particular
// command or metric can additionally require a canonical operation, such as
// Kick and its roster view. These checks apply to the grantor alone.
func needsReview(g sa.Grant) bool {
	switch g.Action {
	case "actions.run":
		return g.TemplatePermission != nil || slices.ContainsFunc(g.Selectors, func(sel sa.Selector) bool { return !sa.ReviewedCommand(sel) })
	case "metrics.view":
		return g.TemplatePermission != nil || slices.ContainsFunc(g.Selectors, func(sel sa.Selector) bool { return !sa.ReviewedMetric(sel) })
	}
	return false
}

func definitionRequirements(d sa.PermissionDefinition) []string {
	if d.Action != "metrics.view" && (d.Action != "actions.run" || d.Meaning["classified"] != true) {
		return nil
	}
	required, _ := d.Meaning["requires"].([]string)
	return required
}

// Retain server.view as evidence that the installed definition was checked,
// even for a command with no additional effects. Older reviews have no list.
func effectChecks(required []string) ([]sa.Grant, bool) {
	if !slices.Contains(required, "server.view") {
		return nil, false
	}
	var checks []sa.Grant
	for i, id := range required {
		if slices.Contains(required[:i], id) {
			return nil, false
		}
		if id == "server.view" {
			continue
		}
		a, ok := sa.Lookup(id)
		if !ok || a.SelectorKind != sa.NoSelector || slices.ContainsFunc(a.Required, func(view string) bool {
			return !slices.Contains(required, view)
		}) {
			return nil, false
		}
		checks = append(checks, sa.Grant{Action: id})
	}
	return checks, true
}

// Direct handoffs have a verified effective template, including when a
// review predates saved prerequisites. Use the approved definition selected
// by qualifiedGrant, never a command ID or a digest supplied in isolation.
func (t Target) effectChecks(g sa.Grant) ([]sa.Grant, bool) {
	if !needsReview(g) {
		return nil, true
	}
	ref := g.TemplatePermission
	if ref == nil || ref.Template != t.Template || t.Unverified[ref.ID] || t.Definitions[ref.ID] != ref.Definition {
		return nil, false
	}
	for _, d := range t.effectivePermissions {
		if d.ID == ref.ID && d.Action == g.Action && d.Definition == ref.Definition {
			return effectChecks(definitionRequirements(d))
		}
	}
	return nil, false
}

// EffectChecks verifies a qualified grant for future matching installations.
// A namespace may be empty. A different installation cannot serve as proof.
func (s *ScopeTemplates) EffectChecks(ctx context.Context, q db.Reader, g sa.Grant) ([]sa.Grant, bool, error) {
	if !needsReview(g) {
		return nil, true, nil
	}
	ref := g.TemplatePermission
	if ref == nil {
		return nil, false, nil
	}
	p, err := s.review(ctx, q, ref.Template)
	if err != nil {
		return nil, false, err
	}
	current := p.Permissions[ref.ID]
	if current.Definition != ref.Definition || current.Grant.Action != g.Action || !slices.Equal(current.Grant.Selectors, g.Selectors) {
		return nil, false, nil
	}
	checks, ok := effectChecks(p.requirements[ref.ID])
	return checks, ok, nil
}
