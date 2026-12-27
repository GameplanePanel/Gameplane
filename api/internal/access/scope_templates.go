package access

import (
	"context"
	"fmt"
	"slices"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// ScopeTemplates caches the panel's current approvals for one SQL policy
// snapshot. Delegating a scope must include contributions to future matching
// servers, even when the namespace is empty. Keep the expanded grants out of
// the role definition sent to the client.
type ScopeTemplates struct {
	contributions map[string][]sa.Grant
	permissions   map[[2]string]sa.Grant
	reviews       map[string]Publication
}

// Expand returns the rights covered by a live inherited role and whether
// every custom template selection can still be verified.
func (s *ScopeTemplates) Expand(ctx context.Context, q db.Reader, role string, stored []sa.Grant) ([]sa.Grant, bool, error) {
	if s.contributions == nil {
		grants, err := db.PublishedRoleGrants(ctx, q)
		if err != nil {
			return nil, false, fmt.Errorf("load inherited template contributions: %w", err)
		}
		s.contributions = grants
	}
	out := slices.Clone(s.contributions[role])
	for _, g := range stored {
		ref := g.TemplatePermission
		if ref == nil {
			if err := sa.ValidateGrant(g); err != nil {
				return nil, false, fmt.Errorf("validate inherited server grant: %w", err)
			}
			out = append(out, g)
			continue
		}
		approval, err := s.lookup(ctx, q, *ref)
		if err != nil {
			return nil, false, fmt.Errorf("resolve inherited template selection: %w", err)
		}
		live, complete := approval.qualify(g)
		if !complete {
			return nil, false, nil
		}
		out = append(out, live)
	}
	return out, true, nil
}

func (s *ScopeTemplates) lookup(ctx context.Context, q db.Reader, ref sa.PermissionReference) (approved, error) {
	if s.permissions == nil {
		grants, err := db.PublishedTemplateGrants(ctx, q)
		if err != nil {
			return approved{}, fmt.Errorf("read selectable template permissions: %w", err)
		}
		s.permissions = make(map[[2]string]sa.Grant, len(grants))
		for _, g := range grants {
			id := g.TemplatePermission
			s.permissions[[2]string{id.Template, id.ID}] = g
		}
	}
	g, ok := s.permissions[[2]string{ref.Template, ref.ID}]
	if !ok {
		return approved{}, nil
	}
	p := approved{grant: g, definition: g.TemplatePermission.Definition}
	if p.definition == ref.Definition {
		return p, nil
	}
	review, err := s.review(ctx, q, ref.Template)
	if err != nil {
		return approved{}, err
	}
	current := review.Permissions[ref.ID]
	if current.Definition == p.definition && current.Grant.Action == g.Action && slices.Equal(current.Grant.Selectors, g.Selectors) {
		p.predecessors = review.predecessors[ref.ID]
	}
	return p, nil
}

func (s *ScopeTemplates) review(ctx context.Context, q db.Reader, identity string) (Publication, error) {
	if p, ok := s.reviews[identity]; ok {
		return p, nil
	}
	p, err := ReadPublication(ctx, q, identity)
	if err != nil {
		return Publication{}, fmt.Errorf("read inherited permission history: %w", err)
	}
	if s.reviews == nil {
		s.reviews = make(map[string]Publication)
	}
	s.reviews[identity] = p
	return p, nil
}
