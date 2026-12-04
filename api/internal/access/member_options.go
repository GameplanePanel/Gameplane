package access

import (
	"context"
	"slices"
	"sort"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// MemberOptions contains the assignable choices for one reviewer on one UID.
type MemberOptions struct {
	UID        string          `json:"uid"`
	Roles      []RoleOption    `json:"roles"`
	Grants     []sa.Grant      `json:"grants"`
	Decisions  []Decision      `json:"decisions"`
	Management map[string]bool `json:"management"`
	Owner      *MemberSource   `json:"owner,omitempty"`
	Inherited  []MemberSource  `json:"inherited"`
}

// RoleOption is an active current-template role within the reviewer's ceiling.
type RoleOption struct {
	ID     string     `json:"id"`
	Name   string     `json:"name"`
	Grants []sa.Grant `json:"grants"`
}

// Options expands only the reviewed choices the caller could actually assign.
// Dormant grants remain visible within the ceiling, with availability reported.
func Options(ctx context.Context, q db.Reader, server Server, actor Snapshot) (MemberOptions, error) {
	t := server.Target
	out := MemberOptions{UID: t.UID, Roles: []RoleOption{}, Grants: []sa.Grant{}, Decisions: []Decision{}}
	out.Management = map[string]bool{}
	for _, verb := range []string{"view", "invite", "edit", "remove"} {
		id := "members." + verb
		g := server.Gates(ctx)
		base := g.Resolve
		g.Resolve = func(req Request, a sa.Action) ([]Request, bool) {
			// Account-specific transfer and pending-review checks run in
			// the subject preview. This describes which controls to present.
			if a.Check == "delegation-ceiling-and-pending-review" {
				return nil, true
			}
			return base(req, a)
		}
		out.Management[verb] = actor.Decide(Request{Action: id, Operation: Projection(id)}, g).Status == Permitted
	}
	rows, err := q.QueryContext(ctx, "SELECT id,name,template_identity FROM server_access_roles WHERE retired=0 AND (template_identity='' OR template_identity=?) ORDER BY name,id", t.Template)
	if err != nil {
		return out, err
	}
	var roles []RoleOption
	for rows.Next() {
		var candidate RoleOption
		var template string
		if err = rows.Scan(&candidate.ID, &candidate.Name, &template); err != nil {
			break
		}
		if template == "" || t.TemplateRoles[candidate.ID] {
			roles = append(roles, candidate)
		}
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		return out, err
	}
	for _, role := range roles {
		rights, err := TransferSet(ctx, q, t, DirectAssignment{RoleIDs: []string{role.ID}}, nil)
		if err != nil {
			return out, err
		}
		if actor.CanTransfer(rights) {
			role.Grants = rights
			out.Roles = append(out.Roles, role)
		}
	}
	seen := map[struct {
		action     string
		sel        sa.Selector
		permission string
	}]bool{}
	add := func(g sa.Grant, sel sa.Selector) {
		ref := ""
		if g.TemplatePermission != nil {
			ref = g.TemplatePermission.ID
		}
		key := struct {
			action     string
			sel        sa.Selector
			permission string
		}{g.Action, sel, ref}
		if seen[key] {
			return
		}
		seen[key] = true
		if sel != (sa.Selector{}) {
			g.Selectors = []sa.Selector{sel}
		}
		if !actor.CanTransfer([]sa.Grant{g}) {
			return
		}
		req := server.Request(g.Action, sel, Projection(g.Action))
		if sel.Mode == "subtree" {
			req.Selector.Mode = "exact"
		}
		d := actor.Decide(req, server.Gates(ctx))
		d.Blocks = nil
		d.Grants = nil
		d.Needed = nil
		out.Grants = append(out.Grants, g)
		out.Decisions = append(out.Decisions, d)
	}
	for _, a := range sa.Catalog() {
		g := sa.Grant{Action: a.ID}
		if a.SelectorKind == sa.NoSelector {
			add(g, sa.Selector{})
			continue
		}
		for _, field := range sa.StaticFields(a.ID) {
			add(g, sa.Selector{Field: field})
		}
		if a.SelectorKind == sa.PathSelector {
			add(g, sa.Selector{Path: ".", Mode: "subtree"})
		}
		for _, sel := range actor.Selections(a.ID) {
			if sel.Template != "" && server.Request(a.ID, sel, Projection(a.ID)).Selector != sel {
				continue
			}
			add(g, sel)
		}
	}
	approved, err := actor.approvedPermissions(ctx, q)
	if err != nil {
		return out, err
	}
	ids := make([]string, 0, len(approved))
	for id := range approved {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		g := approved[id].grant
		selectors := slices.Clone(g.Selectors)
		if len(selectors) == 0 {
			selectors = []sa.Selector{{}}
		}
		for _, sel := range selectors {
			add(g, sel)
		}
	}
	err = out.readMemberSources(ctx, q, actor)
	return out, err
}
