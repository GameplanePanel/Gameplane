package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// Publication holds the administrator's decisions for one verified origin.
type Publication struct {
	Identity        string                         `json:"identity"`
	Permissions     map[string]PublishedPermission `json:"permissions"`
	Declared        map[string][]string            `json:"declared"`
	Recommendations map[string][]string            `json:"activatedRecommendations"`
	Roles           map[string]sa.DeclaredRole     `json:"roles"`
	LastDecision    string                         `json:"lastDecision,omitempty"`
	// Only an explicit panel review can attest that a previous selection
	// still covers this permission. This history never comes from clients.
	predecessors map[string][]string
	requirements map[string][]string
}

type storedPublication struct {
	Publication
	Predecessors map[string][]string `json:"predecessors,omitempty"`
	Requirements map[string][]string `json:"requirements,omitempty"`
}

// PublishedPermission pins the reviewed definition and reapproval generation.
type PublishedPermission struct {
	Definition string   `json:"definition"`
	Grant      sa.Grant `json:"grant"`
	Epoch      int64    `json:"epoch"`
}

// PublicationChange identifies an explicit admin operation on the declarations.
type PublicationChange struct {
	Operation string `json:"operation"`
	ID        string `json:"id,omitempty"`
	Base      string `json:"base,omitempty"`
}

func (change PublicationChange) validSelection() bool {
	switch change.Operation {
	case "approve", "reject", "withdraw":
		return change.ID == "" && change.Base == ""
	case "publish-role", "publish-permission", "reapprove":
		return change.ID != "" && change.Base == ""
	case "activate-recommendation", "withdraw-recommendation", "withdraw-declared":
		return change.ID == "" && sa.IsBaseRole(change.Base)
	}
	return false
}

// PreviewPublication uses the same evaluator and alternate in-memory policy
// for every affected user. Existing approval-epoch suspensions still apply.
func PreviewPublication(ctx context.Context, q db.Reader, subject int64, target Target, p Publication) (Snapshot, error) {
	if p.Identity != target.Template {
		return LoadIn(ctx, q, subject, target)
	}
	s, err := loadAssignments(ctx, q, subject, target, policyChange{})
	if err != nil || !s.enabled {
		return s.withTemplate(templateInputs{}), err
	}
	proposed, err := proposedTemplate(ctx, q, target, p)
	if err != nil {
		return Snapshot{}, err
	}
	return s.withTemplate(proposed), nil
}

// PreparePublicationImpact shares the two sets of template inputs only
// within this server's review transaction. Each person keeps their own
// assignments, Blocks and prerequisites. Return only decisions, since the
// comparison includes access that would resume after account reactivation.
func PreparePublicationImpact(ctx context.Context, q db.Reader, target Target, p Publication, gates Gates) (func(int64) ([]Change, error), error) {
	if p.Identity == "" || p.Identity != target.Template {
		return nil, db.ErrAccessChange
	}
	base := Snapshot{Target: target}
	current, err := base.currentTemplate(ctx, q, true)
	if err != nil {
		return nil, fmt.Errorf("preview current publication: %w", err)
	}
	proposed, err := proposedTemplate(ctx, q, target, p)
	if err != nil {
		return nil, fmt.Errorf("preview proposed publication: %w", err)
	}
	gates = gates.forPublicationReview()
	return func(subject int64) ([]Change, error) {
		assignments, err := loadAssignments(ctx, q, subject, target, policyChange{previewReactivation: true})
		if err != nil {
			return nil, fmt.Errorf("preview publication assignments: %w", err)
		} else if len(p.requirements) == 0 {
			p.requirements = nil
		}
		before, after := assignments.withTemplate(current), assignments.withTemplate(proposed)
		return Preview(before, after, PreviewRequests(before, after, gates), gates), nil
	}, nil
}

func proposedTemplate(ctx context.Context, q db.Reader, t Target, p Publication) (templateInputs, error) {
	current := map[string]approved{}
	for id, perm := range p.Permissions {
		if perm.Definition == "" || t.Unverified[id] || perm.Definition != t.Definitions[id] {
			continue
		}
		g := perm.Grant
		g.TemplatePermission = &sa.PermissionReference{Template: p.Identity, ID: id, Definition: perm.Definition}
		current[id] = approved{grant: g, definition: perm.Definition, predecessors: p.predecessors[id]}
	}
	if len(current) != 0 {
		if err := filterPublicationHistory(ctx, q, t, p, current); err != nil {
			return templateInputs{}, err
		}
	}
	var links []contribution
	for id, r := range p.Roles {
		for _, perm := range r.Permissions {
			links = append(links, contribution{id, perm, "template-role"})
		}
	}
	for _, pair := range []struct {
		source string
		links  map[string][]string
	}{{"declared", p.Declared}, {"recommendation", p.Recommendations}} {
		for role, ids := range pair.links {
			for _, id := range ids {
				links = append(links, contribution{role, id, pair.source})
			}
		}
	}
	slices.SortFunc(links, func(a, b contribution) int {
		if x := strings.Compare(a.role, b.role); x != 0 {
			return x
		}
		if x := strings.Compare(a.permission, b.permission); x != 0 {
			return x
		}
		return strings.Compare(a.source, b.source)
	})
	return templateInputs{current, links}, nil
}

// An existing epoch still needs its original observation. A new epoch
// acknowledges this UID's departure. A matching suspension wins in either
// case, even if a permission has since been withdrawn and republished.
func filterPublicationHistory(ctx context.Context, q db.Reader, t Target, p Publication, current map[string]approved) error {
	args := []any{t.RegistrationUID, t.NamespaceUID, t.UID, p.Identity}
	rows, err := q.QueryContext(ctx, `SELECT p.permission_id,p.approval_epoch,COALESCE(o.departure,'')
		FROM access_template_permissions p LEFT JOIN access_template_observations o ON
		o.registration_uid=? AND o.namespace_uid=? AND o.server_uid=? AND o.template_identity=p.template_identity
		AND o.permission_id=p.permission_id AND o.approval_epoch=p.approval_epoch WHERE p.template_identity=?
		UNION ALL SELECT permission_id,approval_epoch,NULL FROM access_template_suspensions
		WHERE registration_uid=? AND namespace_uid=? AND server_uid=? AND template_identity=?`, append(args, args...)...)
	if err != nil {
		return fmt.Errorf("read proposed approval history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var epoch int64
		var departure sql.NullString
		if err := rows.Scan(&id, &epoch, &departure); err != nil {
			return fmt.Errorf("scan proposed approval history: %w", err)
		}
		if p.Permissions[id].Epoch == epoch && (!departure.Valid || departure.String != t.Departures[id]) {
			delete(current, id)
		}
	}
	return rows.Err()
}

func emptyPublication(identity string) Publication {
	return Publication{Identity: identity, Permissions: map[string]PublishedPermission{}, Declared: map[string][]string{}, Recommendations: map[string][]string{}, Roles: map[string]sa.DeclaredRole{}}
}

// ReadPublication loads the panel-local decision independently of the package.
func ReadPublication(ctx context.Context, q db.Reader, identity string) (Publication, error) {
	var raw string
	err := q.QueryRowContext(ctx, "SELECT policy FROM access_template_reviews WHERE template_identity=?", identity).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return emptyPublication(identity), nil
	}
	if err != nil {
		return emptyPublication(identity), fmt.Errorf("read template review: %w", err)
	}
	return decodePublication(identity, raw)
}

func decodePublication(identity, raw string) (Publication, error) {
	var stored storedPublication
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return emptyPublication(identity), fmt.Errorf("decode template review: %w", err)
	}
	p := stored.Publication
	p.predecessors = stored.Predecessors
	p.requirements = stored.Requirements
	if p.Identity != identity || p.Identity == "" || p.Permissions == nil || p.Declared == nil || p.Roles == nil || p.Recommendations == nil {
		return Publication{}, errors.New("invalid stored template review")
	}
	for id, required := range p.requirements {
		perm, published := p.Permissions[id]
		if _, ok := effectChecks(required); !ok || !published || perm.Grant.Action != "actions.run" && perm.Grant.Action != "metrics.view" {
			return Publication{}, errors.New("invalid stored template prerequisites")
		}
	}
	for id, perm := range p.Permissions {
		if !validMapping(p.Identity, id, perm) {
			return Publication{}, errors.New("invalid stored template permission")
		}
	}
	return p, nil
}

func validMapping(identity, id string, p PublishedPermission) bool {
	g := p.Grant
	action, ok := sa.Lookup(g.Action)
	if !ok || g.TemplatePermission != nil || p.Epoch <= 0 || p.Definition == "" {
		return false
	}
	if action.SelectorKind != sa.NoSelector && (len(g.Selectors) != 1 ||
		g.Selectors[0].Template != identity || g.Selectors[0].Definition != p.Definition) {
		return false
	}
	g.TemplatePermission = &sa.PermissionReference{Template: identity, ID: id, Definition: p.Definition}
	return sa.ValidateGrant(g) == nil
}

// Carry existing choices across a reviewed implementation change only if
// each successive declaration remains within the prior action and selector.
// A broader or disjoint mapping needs a new custom selection.
func (p *Publication) updatePredecessors(id string, prior, next PublishedPermission) {
	if prior.Definition == "" || prior.Definition == next.Definition {
		return
	}
	if prior.Grant.Action == next.Grant.Action {
		var want sa.Selector
		if len(next.Grant.Selectors) != 0 {
			want = next.Grant.Selectors[0]
			want.Definition = prior.Definition
		}
		if prior.Grant.Covers(want) {
			if p.predecessors == nil {
				p.predecessors = make(map[string][]string)
			}
			history := slices.Clone(p.predecessors[id])
			history = slices.DeleteFunc(history, func(def string) bool { return def == next.Definition })
			p.predecessors[id] = append(history, prior.Definition)
			return
		}
	}
	delete(p.predecessors, id)
	if len(p.predecessors) == 0 {
		p.predecessors = nil
	}
}

// Propose computes the replacement in memory. A package or reinstallation
// cannot approve itself. Recommendations never activate as a side effect.
func (p Publication) Propose(c sa.Candidate, change PublicationChange, epoch int64) (Publication, error) {
	if c.Identity != p.Identity || c.Identity == "" || !change.validSelection() {
		return p, db.ErrAccessChange
	}
	p.Permissions = maps.Clone(p.Permissions)
	p.Declared = maps.Clone(p.Declared)
	p.Roles = maps.Clone(p.Roles)
	p.Recommendations = maps.Clone(p.Recommendations)
	p.predecessors = maps.Clone(p.predecessors)
	p.requirements = maps.Clone(p.requirements)
	available := map[string]sa.PermissionDefinition{}
	for _, d := range c.Permissions {
		if _, duplicate := available[d.ID]; duplicate || strings.Contains(d.ID, ":") {
			return p, db.ErrAccessChange
		}
		available[d.ID] = d
	}
	// An extra installed action is never part of a module's approval set,
	// base additions, recommendations or optional role declarations.
	if change.Operation == "publish-permission" || change.Operation == "reapprove" {
		for _, d := range c.QuickActions {
			if d.ID != change.ID {
				continue
			}
			previous, published := p.Permissions[d.ID]
			if published != (change.Operation == "reapprove") || published && epoch <= previous.Epoch {
				return p, db.ErrAccessChange
			}
			if _, duplicate := available[d.ID]; duplicate || d.Action != "actions.run" ||
				d.ID != sa.QuickActionID(d.Selector.ActionID) || d.Meaning["classified"] != true {
				return p, db.ErrAccessChange
			}
			available[d.ID] = d
		}
	}
	publish := func(id string) error {
		d, ok := available[id]
		if !ok || d.Definition == "" || sa.ValidateLocalSelector(d.Action, d.Selector) != nil {
			return db.ErrAccessChange
		}
		g := sa.Grant{Action: d.Action}
		if d.Selector != (sa.Selector{}) {
			sel := d.Selector
			sel.Template, sel.Definition = c.Identity, d.Definition
			g.Selectors = []sa.Selector{sel}
		}
		generation := epoch
		previous := p.Permissions[id]
		if previous.Definition == d.Definition && change.Operation != "reapprove" {
			generation = previous.Epoch
		}
		next := PublishedPermission{d.Definition, g, generation}
		if !validMapping(p.Identity, id, next) || previous.Definition == next.Definition &&
			(previous.Grant.Action != g.Action || !slices.Equal(previous.Grant.Selectors, g.Selectors)) {
			return db.ErrAccessChange
		}
		p.updatePredecessors(id, previous, next)
		p.Permissions[id] = next
		delete(p.requirements, id)
		if required := definitionRequirements(d); len(required) != 0 {
			if _, valid := effectChecks(required); !valid {
				return db.ErrAccessChange
			}
			if p.requirements == nil {
				p.requirements = make(map[string][]string)
			}
			p.requirements[id] = slices.Clone(required)
		}
		return nil
	}
	requirePublished := func(ids []string) bool {
		return len(ids) != 0 && !slices.ContainsFunc(ids, func(id string) bool {
			perm, ok := p.Permissions[id]
			return !ok || perm.Definition != available[id].Definition
		})
	}
	switch change.Operation {
	case "approve":
		for id := range available {
			if err := publish(id); err != nil {
				return p, err
			}
		}
		p.Declared = map[string][]string{}
		for _, base := range c.BaseRoleAdditions {
			if !sa.IsBaseRole(base.BaseRole) || !requirePublished(base.Permissions) {
				return p, db.ErrAccessChange
			}
			p.Declared[base.BaseRole] = slices.Clone(base.Permissions)
		}
		// Publication of a named role makes it selectable. Membership remains
		// a separate assignment, including when the scope presently has no match.
		roles := map[string]sa.DeclaredRole{}
		for _, role := range c.Roles {
			if !requirePublished(role.Permissions) {
				return p, db.ErrAccessChange
			}
			roles[sa.TemplateRoleID(c.Identity, role.ID)] = role
		}
		p.Roles = roles
	case "publish-permission", "reapprove":
		if err := publish(change.ID); err != nil {
			return p, err
		}
	case "publish-role":
		idx := slices.IndexFunc(c.Roles, func(r sa.DeclaredRole) bool { return r.ID == change.ID })
		if idx < 0 {
			return p, db.ErrAccessChange
		}
		role := c.Roles[idx]
		if !requirePublished(role.Permissions) {
			return p, db.ErrAccessChange
		}
		p.Roles[sa.TemplateRoleID(c.Identity, role.ID)] = role
	case "activate-recommendation":
		idx := slices.IndexFunc(c.BaseRoleRecommendations, func(b sa.BaseContribution) bool { return b.BaseRole == change.Base })
		if idx < 0 || !requirePublished(c.BaseRoleRecommendations[idx].Permissions) {
			return p, db.ErrAccessChange
		}
		p.Recommendations[change.Base] = slices.Clone(c.BaseRoleRecommendations[idx].Permissions)
	case "withdraw-recommendation":
		if _, ok := p.Recommendations[change.Base]; !ok {
			return p, db.ErrAccessChange
		}
		delete(p.Recommendations, change.Base)
	case "withdraw-declared":
		if _, ok := p.Declared[change.Base]; !ok {
			return p, db.ErrAccessChange
		}
		delete(p.Declared, change.Base)
	case "withdraw":
		clear(p.Permissions)
		p.predecessors = nil
		p.requirements = nil
		clear(p.Declared)
		clear(p.Roles)
		clear(p.Recommendations)
	case "reject":
	default:
		return p, db.ErrAccessChange
	}
	p.LastDecision = change.Operation
	return p, nil
}

// SavePublication materializes a reviewed replacement under the policy lock.
// Previously referenced withdrawn roles retain their IDs and lose their grants.
func SavePublication(ctx context.Context, tx *sql.Tx, p Publication) error {
	raw, err := json.Marshal(storedPublication{Publication: p, Predecessors: p.predecessors, Requirements: p.requirements})
	if err != nil {
		return fmt.Errorf("encode template review: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO access_template_reviews(template_identity,policy) VALUES (?,?) ON CONFLICT(template_identity) DO UPDATE SET policy=excluded.policy`, p.Identity, string(raw)); err != nil {
		return fmt.Errorf("save template review: %w", err)
	}
	for _, query := range []string{"DELETE FROM access_template_permissions WHERE template_identity=?", "DELETE FROM access_template_contributions WHERE template_identity=?", "DELETE FROM access_template_role_permissions WHERE template_identity=?", "UPDATE server_access_roles SET retired=1 WHERE template_identity=?"} {
		if _, err := tx.ExecContext(ctx, query, p.Identity); err != nil {
			return fmt.Errorf("replace previously published template entries: %w", err)
		}
	}
	for id, perm := range p.Permissions {
		raw, err := json.Marshal(perm.Grant)
		if err != nil {
			return fmt.Errorf("encode published template permission: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO access_template_permissions(template_identity,permission_id,definition,grant_json,approval_epoch) VALUES (?,?,?,?,?)", p.Identity, id, perm.Definition, string(raw), perm.Epoch); err != nil {
			return fmt.Errorf("save published template permission: %w", err)
		}
	}
	for source, links := range map[string]map[string][]string{"declared": p.Declared, "recommendation": p.Recommendations} {
		for base, ids := range links {
			for _, id := range ids {
				if _, err := tx.ExecContext(ctx, "INSERT INTO access_template_contributions(template_identity,base_id,permission_id,source) VALUES (?,?,?,?)", p.Identity, base, id, source); err != nil {
					return fmt.Errorf("save template base contribution: %w", err)
				}
			}
		}
	}
	for key, role := range p.Roles {
		result, err := tx.ExecContext(ctx, `INSERT INTO server_access_roles(id,name,grants,template_identity) VALUES (?,?,'[]',?)
		 ON CONFLICT(id) DO UPDATE SET name=excluded.name,retired=0,revision=server_access_roles.revision+1 WHERE server_access_roles.template_identity=excluded.template_identity`, key, role.DisplayName, p.Identity)
		if err != nil {
			return fmt.Errorf("save published template role: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check saved template role: %w", err)
		}
		if n != 1 {
			return db.ErrAccessConflict
		}
		for _, id := range role.Permissions {
			if _, err := tx.ExecContext(ctx, "INSERT INTO access_template_role_permissions(role_id,template_identity,permission_id) VALUES (?,?,?)", key, p.Identity, id); err != nil {
				return fmt.Errorf("save published role permission: %w", err)
			}
		}
	}
	_, err = tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1")
	if err != nil {
		return fmt.Errorf("advance template review revision: %w", err)
	}
	return nil
}

// SaveReviewedDepartures records the effective targets included in a fresh
// approval. An unchanged approval, rejection or unrelated publication cannot
// acknowledge a departure or lift a suspension.
func SaveReviewedDepartures(ctx context.Context, tx *sql.Tx, before, after Publication, targets []Target) error {
	for _, t := range targets {
		if t.Template != after.Identity || !t.verified() {
			continue
		}
		for id, marker := range t.Departures {
			perm, ok := after.Permissions[id]
			if !ok || t.Unverified[id] || perm.Definition == "" || perm.Definition != t.Definitions[id] || marker == "" || before.Permissions[id].Epoch == perm.Epoch {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO access_template_observations
				(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch,departure)
				VALUES (?,?,?,?,?,?,?)`, t.RegistrationUID, t.NamespaceUID, t.UID, t.Template, id, perm.Epoch, marker); err != nil {
				return fmt.Errorf("save reviewed template departure: %w", err)
			}
		}
	}
	return nil
}
