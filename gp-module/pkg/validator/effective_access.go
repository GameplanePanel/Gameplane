package validator

import (
	"fmt"
	"maps"

	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// EffectiveTemplateAccess adds individual review choices only after the
// caller has verified a controlling Module and the effective template.
func EffectiveTemplateAccess(identity string, spec map[string]any, image, root string, installed bool) (sa.Candidate, bool) {
	candidate, reviewable := EffectiveAccess(identity, spec, image, root)
	if !installed || !reviewable {
		return candidate, reviewable
	}
	return candidate.WithInstalledQuickActions(spec, image, root), true
}

// EffectiveAccess returns individually verified meanings for dispatch. Only a
// complete declaration can be proposed for approval. A removed implementation
// during a rollout must not disable unrelated, previously reviewed controls.
func EffectiveAccess(identity string, spec map[string]any, image, root string) (sa.Candidate, bool) {
	result := sa.Candidate{Identity: identity}
	// Avoid encoding the whole runtime spec when there is nothing to review.
	// An explicit null is a declaration and must still pass validation.
	if _, present := spec["serverAccess"]; !present {
		return result, true
	}
	findings, err := ValidateAccessSpec(spec)
	if err != nil {
		return result, false
	}
	if len(findings) == 0 {
		if complete, err := sa.TemplateCandidate(identity, spec, image, root); err == nil {
			return complete, true
		}
	}
	invalid := map[string]bool{}
	for _, issue := range findings {
		if issue.Field == "spec.serverAccess" {
			return result, false
		}
		invalid[issue.Field] = true
	}
	declarations, _ := spec["serverAccess"].(map[string]any)
	perms, _ := declarations["permissions"].([]any)
	roles, _ := declarations["roles"].([]any)
	if len(perms) > 256 || len(roles) > 64 {
		return result, false
	}
	unique := func(items []any) map[string]int {
		counts := map[string]int{}
		for _, value := range items {
			item, _ := value.(map[string]any)
			id, _ := item["id"].(string)
			counts[id]++
		}
		return counts
	}
	counts := unique(perms)
	valid := map[string]bool{}
	var roleRefs []any
	projected := maps.Clone(spec)
	for i, value := range perms {
		item, _ := value.(map[string]any)
		id, _ := item["id"].(string)
		if id == "" || counts[id] != 1 || invalid[fmt.Sprintf("spec.serverAccess.permissions[%d]", i)] {
			continue
		}
		projected["serverAccess"] = map[string]any{"permissions": []any{item}}
		c, err := sa.TemplateCandidate(identity, projected, image, root)
		if err == nil && len(c.Permissions) == 1 {
			result.Permissions = append(result.Permissions, c.Permissions[0])
			// Role validation needs only local IDs. The real permission and
			// its backing implementation were verified against the full spec.
			roleRefs = append(roleRefs, map[string]any{"id": id, "action": "server.view"})
			valid[id] = true
		}
	}
	counts = unique(roles)
	for _, value := range roles {
		item, _ := value.(map[string]any)
		id, _ := item["id"].(string)
		if id == "" || counts[id] != 1 {
			continue
		}
		refs, _ := item["permissions"].([]any)
		var retained []any
		for _, value := range refs {
			ref, _ := value.(string)
			if valid[ref] {
				retained = append(retained, ref)
			}
		}
		role := maps.Clone(item)
		role["permissions"] = retained
		roleSpec := map[string]any{"serverAccess": map[string]any{"permissions": roleRefs, "roles": []any{role}}}
		if findings, err := ValidateAccessSpec(roleSpec); err == nil && len(findings) == 0 {
			if c, err := sa.TemplateCandidate(identity, roleSpec, "", ""); err == nil && len(c.Roles) == 1 {
				result.Roles = append(result.Roles, c.Roles[0])
			}
		}
	}
	return result, false
}
