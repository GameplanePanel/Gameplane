package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// DirectMembership reads only the named subject's assignment on the live UID.
func DirectMembership(ctx context.Context, q db.Reader, userID int64, t Target) (DirectAssignment, bool, error) {
	var a DirectAssignment
	args := []any{userID, t.RegistrationUID, t.NamespaceUID, t.UID}
	var raw string
	err := q.QueryRowContext(ctx, `SELECT grants FROM server_access_memberships WHERE user_id=? AND registration_uid=? AND namespace_uid=? AND server_uid=?`, args...).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return a, false, nil
	}
	if err != nil {
		return a, false, fmt.Errorf("load direct membership: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &a.Grants); err != nil {
		return a, false, fmt.Errorf("decode direct membership: %w", err)
	}
	rows, err := q.QueryContext(ctx, `SELECT role_id FROM server_access_member_roles WHERE user_id=? AND registration_uid=? AND namespace_uid=? AND server_uid=? ORDER BY role_id`, args...)
	if err != nil {
		return a, false, fmt.Errorf("load direct role references: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return a, false, fmt.Errorf("scan direct role reference: %w", err)
		}
		a.RoleIDs = append(a.RoleIDs, id)
	}
	if err := rows.Err(); err != nil {
		return a, false, fmt.Errorf("iterate direct role references: %w", err)
	}
	return a, true, nil
}

// TransferSet includes dormant role entries and every currently approved
// template contribution to the selected roles. Holding an effective subset
// of an assignment is insufficient authority to change it.
func TransferSet(ctx context.Context, q db.Reader, t Target, a DirectAssignment, previous []string) ([]sa.Grant, error) {
	if len(a.RoleIDs) > 64 || len(a.Grants) > 256 || len(a.RoleIDs) > 0 && len(a.Grants) > 0 {
		return nil, db.ErrAccessChange
	}
	out := slices.Clone(a.Grants)
	seen := map[string]bool{}
	for _, role := range a.RoleIDs {
		var raw, identity string
		var retired int
		err := q.QueryRowContext(ctx, "SELECT grants,template_identity,retired FROM server_access_roles WHERE id=? AND "+db.ServerRoleOnTarget,
			role, t.RegistrationUID, t.NamespaceUID, t.UID).Scan(&raw, &identity, &retired)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("read transferable role: %w", err)
		}
		if err != nil || seen[role] || retired != 0 && !slices.Contains(previous, role) {
			return nil, db.ErrAccessChange
		}
		seen[role] = true
		if identity != "" && (identity != t.Template || !t.TemplateRoles[role]) && !slices.Contains(previous, role) {
			return nil, db.ErrAccessChange
		}
		grants, err := decodeGrants(raw)
		if err != nil {
			return nil, fmt.Errorf("decode transferable grants: %w", err)
		}
		out = append(out, grants...)
		rows, err := q.QueryContext(ctx, `SELECT p.permission_id,p.definition,p.grant_json FROM access_template_permissions p WHERE p.template_identity=? AND
		    (EXISTS(SELECT 1 FROM access_template_contributions c WHERE c.template_identity=p.template_identity AND c.permission_id=p.permission_id AND c.base_id=?) OR
		    EXISTS(SELECT 1 FROM access_template_role_permissions r WHERE r.template_identity=p.template_identity AND r.permission_id=p.permission_id AND r.role_id=?))
		    ORDER BY p.permission_id`, t.Template, role, role)
		if err != nil {
			return nil, fmt.Errorf("load transferable template contributions: %w", err)
		}
		for rows.Next() {
			var id, definition, data string
			if err := rows.Scan(&id, &definition, &data); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("read transferable contribution: %w", err)
			}
			g, err := db.DecodePublishedGrant(sa.PermissionReference{Template: t.Template, ID: id, Definition: definition}, data)
			if err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("decode contribution: %w", err)
			}
			out = append(out, g)
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, fmt.Errorf("iterate transferable contributions: %w", err)
		}
	}
	for _, g := range out {
		if err := sa.ValidateGrant(g); err != nil {
			return nil, fmt.Errorf("%w: %w", db.ErrAccessChange, err)
		}
	}
	return out, nil
}

// CanTransfer checks capability-independent authority, including views and
// intersecting Blocks. A narrow path grant cannot forward a larger subtree.
func (s Snapshot) CanTransfer(grants []sa.Grant) bool {
	return s.transferable(grants, false)
}

// CurrentSelections requires fresh references when choosing custom grants.
// An existing, compatible selection may stay on an otherwise unrelated edit.
// CanTransfer separately enforces the actor's ceiling for the whole assignment.
func (s Snapshot) CurrentSelections(before, next []sa.Grant) bool {
	for _, g := range next {
		ref := g.TemplatePermission
		if ref == nil || (ref.Template == s.Target.Template && ref.Definition != "" && s.approved[ref.ID].definition == ref.Definition) {
			continue
		}
		if !slices.ContainsFunc(before, func(old sa.Grant) bool {
			return old.TemplatePermission != nil && *old.TemplatePermission == *ref &&
				old.Action == g.Action && slices.Equal(old.Selectors, g.Selectors)
		}) {
			return false
		}
	}
	return true
}

// CanRemove lets the primary administrator clean up an obsolete qualified
// reference. Effective grants and prerequisite views still respect Blocks.
func (s Snapshot) CanRemove(grants []sa.Grant) bool {
	return s.transferable(grants, s.PrimaryAdmin)
}

func (s Snapshot) transferable(grants []sa.Grant, discardStale bool) bool {
	qualified := make([]sa.Grant, 0, len(grants))
	for _, g := range grants {
		live, complete := s.qualifiedGrant(g)
		if !complete && !discardStale {
			return false
		}
		if live.Action != "" {
			effects, verified := s.Target.effectChecks(live)
			if !verified && !s.PrimaryAdmin {
				return false
			}
			qualified = append(qualified, effects...)
			qualified = append(qualified, live)
		}
	}
	checks, err := withViews(qualified)
	if err != nil || !s.enabled {
		return false
	}
	for _, g := range checks {
		if strings.HasPrefix(g.Action, "members.") && (s.Target.OwnerID != s.UserID && !s.PrimaryAdmin) {
			return false
		}
		for _, b := range s.blocks {
			if (b.role == "" || s.blockRole(b.role)) && grantsOverlap(sa.Grant{Action: b.action, Selectors: b.selectors}, g) {
				return false
			}
		}
		var selected *sa.PermissionReference
		if g.Action == "actions.run" || g.Action == "metrics.view" {
			selected = g.TemplatePermission
		}
		a, _ := sa.Lookup(g.Action)
		selectors := g.Selectors
		if a.SelectorKind == sa.NoSelector {
			selectors = []sa.Selector{{}}
		}
		for _, sel := range selectors {
			// Authority over one historical transport does not confer the
			// right to forward a canonical grant across all transports.
			for _, op := range a.Operations {
				if len(s.sourcesFor(Request{Action: g.Action, Selector: sel, Operation: op}, selected)) == 0 {
					return false
				}
			}
		}
	}
	return true
}

// PreviewRequests enumerates independently supplied grants and affected
// selectors on both sides, retaining ungranted catalog operations as context.
func PreviewRequests(before, after Snapshot, gates Gates) []Request {
	var out []Request
	seen := map[Request]bool{}
	add := func(id string, sel sa.Selector) {
		r := Request{Action: id, Selector: sel, Operation: Projection(id)}
		if id == "console.send" && gates.server != nil {
			r = gates.server.consoleRequest()
		}
		if !seen[r] {
			out = append(out, r)
			seen[r] = true
		}
	}
	for _, a := range sa.Catalog() {
		if a.SelectorKind == sa.NoSelector {
			add(a.ID, sa.Selector{})
		}
	}
	// A console grant can change the installed buttons without contributing
	// any named selectors of its own. Include those exact commands in impact.
	if server := gates.server; server.installedCommands() {
		for _, id := range server.CommandIDs() {
			r := server.Request("actions.run", sa.Selector{ActionID: id}, Projection("actions.run"))
			if r.Selector.Definition != "" {
				add(r.Action, r.Selector)
			}
		}
	}
	for _, s := range []Snapshot{before, after} {
		for _, entry := range s.allows {
			for _, g := range entry.grants {
				for _, sel := range g.Selectors {
					// Template grants carry the permission digest. Compare the
					// actual command dispatch across both policy snapshots.
					if g.Action == "actions.run" && g.TemplatePermission != nil && gates.server != nil && sel.Template == gates.server.Target.Template {
						sel = gates.server.Request(g.Action, sel, Projection(g.Action)).Selector
					}
					if sel.Mode == "subtree" {
						// A more specific Block can leave the root permitted
						// while denying a child covered by this same grant.
						for _, b := range s.blocks {
							if b.action != g.Action || (b.role != "" && !s.blockRole(b.role)) {
								continue
							}
							for _, child := range b.selectors {
								if child.Template != "" && child.Template != sel.Template && !b.stale {
									continue
								}
								child.Template, child.Definition = sel.Template, sel.Definition
								child.Mode = "exact"
								if (sa.Grant{Action: g.Action, Selectors: []sa.Selector{sel}}).Covers(child) {
									add(g.Action, child)
								}
							}
						}
						sel.Mode = "exact"
					}
					add(g.Action, sel)
				}
			}
		}
	}
	return out
}

// Preview requests identify an implementation. Rebind it to a current
// approval before checking the reviewer's ceiling, including the effects
// that would be lost if the request were treated as a bare selector.
func (s Snapshot) mayPreview(r Request, gates Gates) bool {
	g := sa.Grant{Action: r.Action}
	if r.Selector != (sa.Selector{}) {
		g.Selectors = []sa.Selector{r.Selector}
	}
	if !needsReview(g) {
		return s.CanTransfer([]sa.Grant{g})
	}
	if r.Selector.Template != s.Target.Template || r.Selector.Definition == "" {
		return false
	}
	if r.Action == "actions.run" && (gates.server == nil || !s.currentCommand(gates.server, r.Selector)) {
		return false
	}
	for _, a := range s.approved {
		p := a.grant
		if p.Action != r.Action || p.TemplatePermission == nil || !s.covers(p, r.Selector) {
			continue
		}
		if r.Action == "metrics.view" && !p.Covers(r.Selector) {
			continue
		}
		if s.CanTransfer([]sa.Grant{p}) {
			return true
		}
	}
	return false
}

// DelegatePreview exposes decisions within the reviewer's transferable rights.
// It withholds other people's binding IDs and admin Block inventory.
func DelegatePreview(actor Snapshot, changes []Change, gates Gates) []Change {
	out := []Change{}
	for _, change := range changes {
		if !actor.mayPreview(change.After.Request, gates) {
			continue
		}
		for _, d := range []*Decision{&change.Before, &change.After} {
			d.Needed = nil
			d.Grants = slices.Clone(d.Grants)
			d.Blocks = slices.Clone(d.Blocks)
			for i := range d.Grants {
				d.Grants[i] = Source{Kind: d.Grants[i].Kind}
			}
			for i := range d.Blocks {
				d.Blocks[i] = Source{Kind: "block"}
			}
		}
		out = append(out, change)
	}
	return out
}
