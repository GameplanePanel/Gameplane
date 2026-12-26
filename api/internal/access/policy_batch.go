package access

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	sa "github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// policyBatch is local to one principal, transaction and workload scope. It
// stores ordered SQL inputs. Every target still resolves role applicability,
// template decisions and Block precedence in the normal evaluator.
type policyBatch struct {
	members   map[string]*memberRows
	blocks    map[string][]blockRow
	inherited map[string][]serverRoleRow
	templates map[string]*templateRows
}

const policyBatchSize = 200

// Never share positive assignments across registrations or namespace UIDs.
// Names participate too because they locate stale Blocks on a replacement.
func policyBatchLength(targets []Target) int {
	first := targets[0]
	n := 1
	for n < min(len(targets), policyBatchSize) {
		t := targets[n]
		if !t.verified() || t.Cluster != first.Cluster || t.RegistrationUID != first.RegistrationUID ||
			t.Namespace != first.Namespace || t.NamespaceUID != first.NamespaceUID {
			break
		}
		n++
	}
	return n
}

func readPolicyBatch(ctx context.Context, q db.Reader, userID int64, targets []Target) (*policyBatch, error) {
	members, err := readMemberRows(ctx, q, userID, targets)
	if err != nil {
		return nil, err
	}
	blocks, err := readBlockRows(ctx, q, userID, targets)
	if err != nil {
		return nil, err
	}
	templates, err := readTemplateBatch(ctx, q, targets)
	if err != nil {
		return nil, err
	}
	return &policyBatch{members: members, blocks: blocks, inherited: map[string][]serverRoleRow{}, templates: templates}, nil
}

type serverRoleRow struct{ id, grants, template string }
type memberRows struct {
	grants string
	linked bool
	roles  []serverRoleRow
}

func targetParameters(n int) string { return strings.Repeat("?,", n-1) + "?" }

func readMemberRows(ctx context.Context, q db.Reader, userID int64, targets []Target) (map[string]*memberRows, error) {
	first := targets[0]
	args := []any{userID, first.RegistrationUID, first.NamespaceUID}
	for _, t := range targets {
		args = append(args, t.UID)
	}
	// Track even an orphaned or wrong-target role link for the mixed-form
	// check. Such a role can never supply a grant.
	rows, err := q.QueryContext(ctx, `SELECT a.server_uid,a.grants,m.role_id IS NOT NULL,r.id,r.grants,r.template_identity
 FROM server_access_memberships a
 LEFT JOIN server_access_member_roles m ON m.user_id=a.user_id AND m.registration_uid=a.registration_uid
 AND m.namespace_uid=a.namespace_uid AND m.server_uid=a.server_uid
 LEFT JOIN server_access_roles r ON r.id=m.role_id AND (r.target_server_uid='' OR
 (r.target_registration_uid=m.registration_uid AND r.target_namespace_uid=m.namespace_uid AND r.target_server_uid=m.server_uid))
 WHERE a.user_id=? AND a.registration_uid=? AND a.namespace_uid=? AND a.server_uid IN (`+targetParameters(len(targets))+`)
 ORDER BY a.server_uid,r.id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read direct membership: %w", err)
	}
	defer func() { _ = rows.Close() }()
	members := map[string]*memberRows{}
	for rows.Next() {
		var uid, raw string
		var linked bool
		var id, grants, template sql.NullString
		if err := rows.Scan(&uid, &raw, &linked, &id, &grants, &template); err != nil {
			return nil, fmt.Errorf("scan direct membership: %w", err)
		}
		if members[uid] == nil {
			members[uid] = &memberRows{grants: raw, linked: linked}
		}
		if id.Valid {
			if !grants.Valid || !template.Valid {
				return nil, errors.New("invalid linked server role")
			}
			members[uid].roles = append(members[uid].roles, serverRoleRow{id.String, grants.String, template.String})
		}
	}
	return members, rows.Err()
}

func (s *Snapshot) readMembership(ctx context.Context, q db.Reader, page *policyBatch) error {
	var members map[string]*memberRows
	if page != nil {
		members = page.members
	} else {
		var err error
		members, err = readMemberRows(ctx, q, s.UserID, []Target{s.Target})
		if err != nil {
			return err
		}
	}
	m := members[s.Target.UID]
	if m == nil {
		return nil
	}
	grants, err := decodeGrants(m.grants)
	if err != nil {
		return err
	}
	source := Source{Kind: "direct-role", ID: strconv.FormatInt(s.UserID, 10), Scope: s.Target.UID}
	if len(grants) == 0 {
		return s.applyRoles(source, m.roles)
	}
	if m.linked {
		return errors.New("ambiguous direct membership")
	}
	source.Kind = "direct-grant"
	s.allows = append(s.allows, assignment{source, grants})
	return nil
}

func (s *Snapshot) readRoles(ctx context.Context, q db.Reader, source Source, page *policyBatch, query string, args ...any) error {
	if page != nil {
		if roles, ok := page.inherited[source.ID]; ok {
			return s.applyRoles(source, roles)
		}
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("read live server roles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var roles []serverRoleRow
	for rows.Next() {
		var r serverRoleRow
		if err := rows.Scan(&r.id, &r.grants, &r.template); err != nil {
			return fmt.Errorf("scan server role: %w", err)
		}
		roles = append(roles, r)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate server roles: %w", err)
	}
	if page != nil {
		page.inherited[source.ID] = roles
	}
	return s.applyRoles(source, roles)
}

func (s *Snapshot) applyRoles(source Source, roles []serverRoleRow) error {
	for _, r := range roles {
		if r.template != "" && (r.template != s.Target.Template || !s.Target.TemplateRoles[r.id]) {
			if s.Target.Template == "" && s.Target.verified() {
				if s.unverifiedRoles == nil {
					s.unverifiedRoles = map[string]bool{}
				}
				s.unverifiedRoles[r.id] = true
			}
			continue
		}
		// Retired roles remain live on existing references. Published template
		// roles resolve only their approved local permission references.
		s.roles[r.id] = true
		entry := assignment{source: source}
		entry.source.Role = r.id
		if r.template == "" {
			grants, err := decodeGrants(r.grants)
			if err != nil {
				return err
			}
			entry.grants = grants
		}
		s.allows = append(s.allows, entry)
	}
	return nil
}

type blockRow struct {
	id, role, reg, ns, uid, action, selectors string
	position                                  int
}

func readBlockRows(ctx context.Context, q db.Reader, userID any, targets []Target) (map[string][]blockRow, error) {
	first := targets[0]
	args := []any{userID, first.Cluster, first.Namespace}
	names := make(map[string][]blockRow)
	for _, t := range targets {
		args = append(args, t.Name)
	}
	rows, err := q.QueryContext(ctx, `SELECT id,COALESCE(subject_role,''),registration_uid,namespace_uid,server_uid,action,selectors,server_name
 FROM access_blocks WHERE (subject_user=? OR subject_role IS NOT NULL) AND cluster=? AND namespace=?
 AND (server_name='' OR server_name IN (`+targetParameters(len(targets))+`)) ORDER BY id`, args...)
	if err != nil {
		return nil, fmt.Errorf("read server Blocks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for pos := 0; rows.Next(); pos++ {
		row := blockRow{position: pos}
		var name string
		if err := rows.Scan(&row.id, &row.role, &row.reg, &row.ns, &row.uid, &row.action, &row.selectors, &name); err != nil {
			return nil, fmt.Errorf("scan Block: %w", err)
		}
		names[name] = append(names[name], row)
	}
	return names, rows.Err()
}

func (s *Snapshot) readBlocks(ctx context.Context, q db.Reader, page *policyBatch) error {
	t := s.Target
	var inputs map[string][]blockRow
	if page != nil {
		inputs = page.blocks
	} else {
		var userID any
		if !s.prospective {
			userID = s.UserID
		}
		var err error
		inputs, err = readBlockRows(ctx, q, userID, []Target{t})
		if err != nil {
			return err
		}
	}
	// Keep one copy of each namespace Block. The query position preserves
	// the database's ORDER BY id even under a non-binary collation.
	common, named := inputs[""], inputs[t.Name]
	for len(common)+len(named) > 0 {
		var r blockRow
		if len(named) == 0 || len(common) > 0 && common[0].position < named[0].position {
			r, common = common[0], common[1:]
		} else {
			r, named = named[0], named[1:]
		}
		if r.role != "" && !s.blockRole(r.role) {
			continue
		}
		b := block{id: r.id, role: r.role, action: r.action}
		if err := json.Unmarshal([]byte(r.selectors), &b.selectors); err != nil {
			return fmt.Errorf("decode Block selectors: %w", err)
		}
		if err := sa.ValidateGrant(sa.Grant{Action: b.action, Selectors: b.selectors}); err != nil {
			return fmt.Errorf("validate Block: %w", err)
		}
		b.stale = r.reg != t.RegistrationUID || r.ns != t.NamespaceUID || r.uid != "" && r.uid != t.UID
		s.blocks = append(s.blocks, b)
	}
	return nil
}
