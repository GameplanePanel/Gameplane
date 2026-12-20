package access

import sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"

// FullBaselineRead permits the existing redacted server-object projection.
// With any applicable Block, build a projection field-by-field.
func (s Snapshot) FullBaselineRead() bool {
	return s.enabled && len(s.blocks) == 0 && (s.PrimaryAdmin || s.Target.OwnerID == s.UserID || s.HasFleet("servers:read"))
}

// OwnerAuthority is used for delete, wipe, transfer and appointing a manager.
// A server Administrator role supplies neither ownership nor a target wildcard.
func (s Snapshot) OwnerAuthority(g Gates) bool {
	return (s.PrimaryAdmin || s.Target.OwnerID == s.UserID) &&
		s.Decide(Request{Action: "server.view", Operation: Projection("server.view")}, g).Status == Permitted
}

// HasFleet checks an independently scoped fleet permission for this target.
// Selector/protected-field and credential limits still apply at the operation.
func (s Snapshot) HasFleet(key string) bool {
	return s.HasFleetAt(key, true)
}

// HasFleetAt restricts cluster-wide duties to primary and whole-cluster
// sources even when the selected resource is in a named namespace.
func (s Snapshot) HasFleetAt(key string, allowNamespace bool) bool {
	if !s.enabled {
		return false
	}
	if s.PrimaryAdmin {
		return true
	}
	for _, g := range s.fleet {
		if g.key == key && (!g.namespaced || allowNamespace) {
			return true
		}
	}
	return false
}

// Selections lists the actually selected targets for a permission, including
// selectors to project or preview. Each still requires a decision and the
// caller's own visibility before it can be returned.
func (s Snapshot) Selections(id string) []sa.Selector {
	var out []sa.Selector
	seen := map[sa.Selector]bool{}
	for _, a := range s.allows {
		for _, g := range a.grants {
			if g.Action == id {
				for _, sel := range g.Selectors {
					if !seen[sel] {
						out = append(out, sel)
						seen[sel] = true
					}
				}
			}
		}
	}
	return out
}
