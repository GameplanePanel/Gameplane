package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Suspension records that this UID observed a change to approved semantics.
// A new approval epoch is required to lift it, even after a package rollback.
type Suspension struct {
	Permission string
	Epoch      int64
}

// PersistSuspensions is idempotent. A background rollout verifier may call
// this under its transaction; Load does so for any discrepancy it observes.
func (s Snapshot) PersistSuspensions(ctx context.Context, ex db.Execer) error {
	t := s.Target
	for _, susp := range s.Mismatches {
		_, err := ex.ExecContext(ctx, `INSERT INTO access_template_suspensions
			(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch)
			VALUES (?,?,?,?,?,?) ON CONFLICT DO NOTHING`, t.RegistrationUID, t.NamespaceUID, t.UID, t.Template, susp.Permission, susp.Epoch)
		if err != nil {
			return fmt.Errorf("suspend changed template permission: %w", err)
		}
	}
	return nil
}

type approved struct {
	grant        sa.Grant
	definition   string
	predecessors []string
}

type contribution struct {
	role, permission, source string
}

// templateInputs contains only installation-specific data. Applying the
// inputs qualifies each assignment independently and retains its source.
type templateInputs struct {
	permissions map[string]approved
	links       []contribution
}

// applyTemplate builds fresh grant slices, so one subject's assignments
// can be compared against both inputs without mutating either policy.
func (a policyAssignments) withTemplate(inputs templateInputs) Snapshot {
	s := Snapshot(a)
	if s.enabled {
		s.applyTemplate(inputs.permissions, inputs.links)
	}
	return s
}

func (s *Snapshot) readTemplate(ctx context.Context, q db.Reader) error {
	inputs, err := s.currentTemplate(ctx, q, false)
	if err != nil {
		return err
	}
	s.applyTemplate(inputs.permissions, inputs.links)
	return nil
}

func (s *Snapshot) currentTemplate(ctx context.Context, q db.Reader, allRoles bool) (templateInputs, error) {
	if s.Target.Template == "" || s.Target.Definitions == nil {
		return templateInputs{}, nil
	}
	permissions, err := s.approvedPermissions(ctx, q)
	if err != nil {
		return templateInputs{}, err
	}
	var links []contribution
	if len(permissions) != 0 && (allRoles || len(s.roles) != 0) {
		err = readTemplateLinks(ctx, q, []any{s.Target.Template}, func(_ string, link contribution) {
			if allRoles || s.roles[link.role] {
				links = append(links, link)
			}
		})
		if err != nil {
			return templateInputs{}, err
		}
	}
	return templateInputs{permissions, links}, nil
}

func readTemplateLinks(ctx context.Context, q db.Reader, identities []any, add func(string, contribution)) error {
	in := targetParameters(len(identities))
	rows, err := q.QueryContext(ctx, `SELECT template_identity,base_id,permission_id,source FROM access_template_contributions WHERE template_identity IN (`+in+`)
		UNION ALL SELECT template_identity,role_id,permission_id,'template-role' FROM access_template_role_permissions WHERE template_identity IN (`+in+`)
		ORDER BY 1,2,3,4`, append(identities, identities...)...)
	if err != nil {
		return fmt.Errorf("read template contributions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var identity string
		var link contribution
		if err := rows.Scan(&identity, &link.role, &link.permission, &link.source); err != nil {
			return fmt.Errorf("scan template contribution: %w", err)
		}
		add(identity, link)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate template contributions: %w", err)
	}
	return nil
}

type approvalRow struct {
	id, definition, raw string
	epoch               int64
}

func (s *Snapshot) approvedPermissions(ctx context.Context, q db.Reader) (map[string]approved, error) {
	t := s.Target
	// Validate the review once, before any grants, even if none remain.
	// Older installations can also have permissions without a stored review.
	rows, err := q.QueryContext(ctx, `SELECT TRUE AS is_review,policy,'' AS permission_id,'','',0,''
		FROM access_template_reviews WHERE template_identity=?
		UNION ALL SELECT FALSE,'',p.permission_id,p.definition,p.grant_json,p.approval_epoch,COALESCE(o.departure,'')
		FROM access_template_permissions p LEFT JOIN access_template_observations o ON
		o.registration_uid=? AND o.namespace_uid=? AND o.server_uid=? AND o.template_identity=p.template_identity
		AND o.permission_id=p.permission_id AND o.approval_epoch=p.approval_epoch WHERE p.template_identity=?
		AND NOT EXISTS (SELECT 1 FROM access_template_suspensions x WHERE x.registration_uid=? AND x.namespace_uid=?
			AND x.server_uid=? AND x.template_identity=p.template_identity AND x.permission_id=p.permission_id AND x.approval_epoch=p.approval_epoch)
		ORDER BY is_review DESC,permission_id`, t.Template, t.RegistrationUID, t.NamespaceUID, t.UID, t.Template, t.RegistrationUID, t.NamespaceUID, t.UID)
	if err != nil {
		return nil, fmt.Errorf("read approved permissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var review Publication
	current := map[string]approved{}
	for rows.Next() {
		var row approvalRow
		var isReview bool
		var policy, reviewed string
		if err := rows.Scan(&isReview, &policy, &row.id, &row.definition, &row.raw, &row.epoch, &reviewed); err != nil {
			return nil, fmt.Errorf("scan permission approval: %w", err)
		}
		if isReview {
			review, err = decodePublication(t.Template, policy)
			if err != nil {
				return nil, fmt.Errorf("load approved permission history: %w", err)
			}
			continue
		}
		if err := s.checkApproval(current, row, reviewed, review); err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate approved permissions: %w", err)
	}
	return current, nil
}

// Both point reads and inventory compare the live effective meaning and
// departure against the reviewed epoch before interpreting a published grant.
func (s *Snapshot) checkApproval(current map[string]approved, row approvalRow, reviewed string, review Publication) error {
	t, id := s.Target, row.id
	if t.Unverified[id] {
		return nil
	}
	if row.definition == "" || t.Definitions[id] != row.definition || t.Departures[id] != reviewed {
		s.Mismatches = append(s.Mismatches, Suspension{Permission: id, Epoch: row.epoch})
		return nil
	}
	g, err := db.DecodePublishedGrant(sa.PermissionReference{Template: t.Template, ID: id, Definition: row.definition}, row.raw)
	if err != nil {
		return fmt.Errorf("decode approved permission: %w", err)
	}
	p := approved{grant: g, definition: row.definition}
	if perm, found := review.Permissions[id]; found {
		if perm.Definition != p.definition || perm.Epoch != row.epoch ||
			perm.Grant.Action != p.grant.Action || !slices.Equal(perm.Grant.Selectors, p.grant.Selectors) {
			return fmt.Errorf("permission %q differs from its template review", id)
		}
		p.predecessors = review.predecessors[id]
	}
	current[id] = p
	return nil
}

// qualifiedGrant intersects a stored grant with the reviewed declaration on
// this target. The second result records whether the complete request matched.
func (s Snapshot) qualifiedGrant(g sa.Grant) (sa.Grant, bool) {
	ref := g.TemplatePermission
	if ref == nil {
		return g, true
	}
	p, ok := s.approved[ref.ID]
	if !ok || ref.Template != s.Target.Template || s.Target.Unverified[ref.ID] {
		return sa.Grant{}, false
	}
	return p.qualify(g)
}

func (p approved) qualify(g sa.Grant) (sa.Grant, bool) {
	ref := g.TemplatePermission
	if ref == nil || g.Action != p.grant.Action || sa.ValidateGrant(g) != nil {
		return sa.Grant{}, false
	}
	changed := ref.Definition != p.definition
	if changed && !slices.Contains(p.predecessors, ref.Definition) {
		return sa.Grant{}, false
	}
	// Never rewrite the persisted assignment or the caller's preview input.
	current := *ref
	current.Definition = p.definition
	g.TemplatePermission = &current
	if len(g.Selectors) == 0 {
		g.Selectors = p.grant.Selectors
		return g, true
	}
	selected := make([]sa.Selector, 0, len(g.Selectors))
	complete := true
	for _, sel := range g.Selectors {
		if sel.Template != ref.Template || sel.Definition != ref.Definition {
			complete = false
			continue
		}
		sel.Definition = p.definition
		if p.grant.Covers(sel) {
			if !slices.Contains(selected, sel) {
				selected = append(selected, sel)
			}
			continue
		}
		// If the publication narrowed to a child of the stored selection,
		// keep only the overlap. Never replace a disjoint or narrower choice.
		if changed && len(p.grant.Selectors) == 1 &&
			(sa.Grant{Action: g.Action, Selectors: []sa.Selector{sel}}).Covers(p.grant.Selectors[0]) {
			if !slices.Contains(selected, p.grant.Selectors[0]) {
				selected = append(selected, p.grant.Selectors[0])
			}
			continue
		}
		complete = false
	}
	if len(selected) == 0 {
		return sa.Grant{}, false
	}
	g.Selectors = selected
	return g, complete
}

func (s *Snapshot) applyTemplate(current map[string]approved, links []contribution) {
	s.approved = current
	initial := s.allows
	s.allows = nil
	for _, a := range initial {
		grants := make([]sa.Grant, 0, len(a.grants))
		for _, g := range a.grants {
			if live, _ := s.qualifiedGrant(g); live.Action != "" {
				grants = append(grants, live)
			}
		}
		a.grants = grants
		s.allows = append(s.allows, a)
		for _, link := range links {
			if a.source.Role != link.role {
				continue
			}
			if link.source == "template-role" {
				if !s.Target.TemplateRoles[link.role] {
					continue
				}
			} else if !sa.IsBaseRole(link.role) {
				continue
			}
			p, ok := current[link.permission]
			if !ok {
				continue
			}
			source := a.source
			source.Kind = link.source
			source.ID = s.Target.Template + "/" + link.permission
			s.allows = append(s.allows, assignment{source: source, grants: []sa.Grant{p.grant}})
		}
	}
}
