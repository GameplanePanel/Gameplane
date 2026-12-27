package access

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// One batch covers a single registration and namespace UID in one policy
// transaction. Template inputs are shared, never a server's approval result.
type templateRows struct {
	review      Publication
	permissions []approvalRow
	links       []contribution
	history     map[approvalKey]approvalHistory
}

type approvalKey struct {
	uid, permission string
	epoch           int64
}

type approvalHistory struct {
	departure string
	suspended bool
}

func readTemplateBatch(ctx context.Context, q db.Reader, targets []Target) (map[string]*templateRows, error) {
	batch := make(map[string]*templateRows)
	var identities []any
	for _, t := range targets {
		if t.Template != "" && t.Definitions != nil && batch[t.Template] == nil {
			batch[t.Template] = &templateRows{}
			identities = append(identities, t.Template)
		}
	}
	if len(identities) == 0 {
		return batch, nil
	}
	if err := readTemplateApprovals(ctx, q, identities, batch); err != nil {
		return nil, err
	}
	// Unpublished templates have no permission to contribute. A stored
	// review still needs validation even if all its permissions were withdrawn.
	var published, uids []any
	for _, t := range targets {
		rows := batch[t.Template]
		if t.Definitions == nil || rows == nil || len(rows.permissions) == 0 {
			continue
		}
		if rows.history == nil {
			rows.history = make(map[approvalKey]approvalHistory)
			published = append(published, t.Template)
		}
		uids = append(uids, t.UID)
	}
	if len(uids) == 0 {
		return batch, nil
	}
	if err := readApprovalHistory(ctx, q, targets[0], uids, batch); err != nil {
		return nil, err
	}
	err := readTemplateLinks(ctx, q, published, func(identity string, link contribution) {
		rows := batch[identity]
		rows.links = append(rows.links, link)
	})
	if err != nil {
		return nil, err
	}
	return batch, nil
}

// Read each policy document and permission once, including permissions that
// predate stored reviews. A join would duplicate the review for every grant.
func readTemplateApprovals(ctx context.Context, q db.Reader, identities []any, batch map[string]*templateRows) error {
	in := targetParameters(len(identities))
	rows, err := q.QueryContext(ctx, `SELECT template_identity,policy,'','','',0 FROM access_template_reviews WHERE template_identity IN (`+in+`)
		UNION ALL SELECT template_identity,NULL,permission_id,definition,grant_json,approval_epoch FROM access_template_permissions
		WHERE template_identity IN (`+in+`) ORDER BY 1,3`, append(identities, identities...)...)
	if err != nil {
		return fmt.Errorf("read inventory template approvals: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var identity string
		var policy sql.NullString
		var row approvalRow
		if err := rows.Scan(&identity, &policy, &row.id, &row.definition, &row.raw, &row.epoch); err != nil {
			return fmt.Errorf("scan inventory template approval: %w", err)
		}
		group := batch[identity]
		if !policy.Valid {
			group.permissions = append(group.permissions, row)
			continue
		}
		group.review, err = decodePublication(identity, policy.String)
		if err != nil {
			return fmt.Errorf("load approved permission history: %w", err)
		}
	}
	return rows.Err()
}

// Read only sparse, current-epoch history. A permission with no observation
// has an empty reviewed departure. A suspension wins even if both rows exist.
func readApprovalHistory(ctx context.Context, q db.Reader, scope Target, uids []any, batch map[string]*templateRows) error {
	args := append([]any{scope.RegistrationUID, scope.NamespaceUID}, uids...)
	filter := ` JOIN access_template_permissions USING (template_identity,permission_id,approval_epoch)
		WHERE registration_uid=? AND namespace_uid=? AND server_uid IN (` + targetParameters(len(uids)) + `)`
	rows, err := q.QueryContext(ctx, `SELECT template_identity,server_uid,permission_id,approval_epoch,departure FROM access_template_observations`+filter+`
		UNION ALL SELECT template_identity,server_uid,permission_id,approval_epoch,NULL FROM access_template_suspensions`+filter,
		append(args, args...)...)
	if err != nil {
		return fmt.Errorf("read inventory template history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var identity string
		var key approvalKey
		var departure sql.NullString
		if err := rows.Scan(&identity, &key.uid, &key.permission, &key.epoch, &departure); err != nil {
			return fmt.Errorf("scan inventory template history: %w", err)
		}
		group := batch[identity]
		if group == nil || group.history == nil {
			continue
		}
		h := group.history[key]
		if departure.Valid {
			h.departure = departure.String
		} else {
			h.suspended = true
		}
		group.history[key] = h
	}
	return rows.Err()
}

func (s *Snapshot) applyTemplateBatch(rows *templateRows) error {
	t := s.Target
	if t.Template == "" || t.Definitions == nil {
		s.applyTemplate(nil, nil)
		return nil
	}
	current := make(map[string]approved)
	for _, row := range rows.permissions {
		h := rows.history[approvalKey{t.UID, row.id, row.epoch}]
		if h.suspended {
			continue
		}
		if err := s.checkApproval(current, row, h.departure, rows.review); err != nil {
			return err
		}
	}
	var links []contribution
	for _, link := range rows.links {
		if s.roles[link.role] {
			links = append(links, link)
		}
	}
	s.applyTemplate(current, links)
	return nil
}
