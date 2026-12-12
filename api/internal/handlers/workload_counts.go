package handlers

import (
	"maps"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/access"
)

// An incomplete inventory supplies a lower bound only when at least one
// authorized match was observed. No observation is not proof of zero.
type scopeCount struct {
	State string `json:"state"`
	Count *int   `json:"count,omitempty"`
}

func observed(n int, incomplete bool) scopeCount {
	if !incomplete {
		return scopeCount{State: "exact", Count: &n}
	}
	if n == 0 {
		return scopeCount{State: "unknown"}
	}
	return scopeCount{State: "partial", Count: &n}
}

type templateCount struct {
	Template      string     `json:"templateIdentity"`
	Installations []string   `json:"installations"`
	Matches       scopeCount `json:"matches"`
}

type inheritedCount struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Template  string          `json:"templateIdentity,omitempty"`
	Matches   scopeCount      `json:"matches"`
	Templates []templateCount `json:"templates"`
}

type inheritanceCounts struct {
	Matches   scopeCount       `json:"matches"`
	Templates []templateCount  `json:"templates"`
	Roles     []inheritedCount `json:"roles"`
}

type scopeCounts struct {
	Servers          scopeCount        `json:"servers"`
	NewlyVisible     scopeCount        `json:"newlyVisible"`
	LosingVisibility scopeCount        `json:"losingVisibility"`
	Before           inheritanceCounts `json:"before"`
	After            inheritanceCounts `json:"after"`
}

func scopeVisibilityCounts(rows []scopeCoverage, incomplete bool) (scopeCount, scopeCount) {
	gained, lost := 0, 0
	for _, row := range rows {
		up, down := false, false
		for _, v := range row.Visibility {
			before, after := v.Change.Before.Status == access.Permitted, v.Change.After.Status == access.Permitted
			up = up || !before && after
			down = down || before && !after
		}
		if up {
			gained++
		}
		if down {
			lost++
		}
	}
	return observed(gained, incomplete), observed(lost, incomplete)
}

type templateGroup struct {
	names []string
	n     int
}

func matchingCounts(rows []scopeCoverage, roles []inheritedRole, before, incomplete bool) (scopeCount, []templateCount) {
	count := 0
	groups := map[string]*templateGroup{}
	unknownTemplate := false
	unknownMatch := false
	for _, row := range rows {
		matches := row.AfterRoles
		if before {
			matches = row.BeforeRoles
		}
		matched := slices.ContainsFunc(roles, func(r inheritedRole) bool { return slices.Contains(matches, r.ID) })
		if !matched {
			if row.Template == "" && len(roles) > 0 {
				unknownMatch = true
			}
			continue
		}
		count++
		if row.Template == "" {
			unknownTemplate = true
			continue
		}
		g := groups[row.Template]
		if g == nil {
			g = &templateGroup{names: []string{}}
			groups[row.Template] = g
		}
		g.n++
		if row.Installation != "" {
			g.names = append(g.names, row.Installation)
		}
	}
	templates := []templateCount{}
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		g := groups[id]
		slices.Sort(g.names)
		templates = append(templates, templateCount{Template: id, Installations: slices.Compact(g.names), Matches: observed(g.n, incomplete || unknownTemplate || unknownMatch)})
	}
	return observed(count, len(roles) > 0 && (incomplete || unknownMatch)), templates
}

func inheritanceSummary(rows []scopeCoverage, def *workloadRole, before, incomplete bool) inheritanceCounts {
	var roles []inheritedRole
	if def != nil {
		roles = def.ServerRoles
	}
	all, templates := matchingCounts(rows, roles, before, incomplete)
	out := inheritanceCounts{Matches: all, Templates: templates, Roles: []inheritedCount{}}
	for _, r := range roles {
		n, byTemplate := matchingCounts(rows, []inheritedRole{r}, before, incomplete)
		out.Roles = append(out.Roles, inheritedCount{ID: r.ID, Name: r.Name, Template: r.Template, Matches: n, Templates: byTemplate})
	}
	return out
}

func summarizeScope(incomplete bool, rows []scopeCoverage, before, after *workloadRole) scopeCounts {
	return scopeCounts{Servers: observed(len(rows), incomplete), Before: inheritanceSummary(rows, before, true, incomplete), After: inheritanceSummary(rows, after, false, incomplete)}
}
