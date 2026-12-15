package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// LiveServerRole is the current definition. Assignments hold only its ID.
type LiveServerRole struct {
	serveraccess.Role
	Retired          bool   `json:"retired"`
	Revision         int64  `json:"revision"`
	TemplateIdentity string `json:"templateIdentity,omitempty"`
	Deletable        *bool  `json:"deletable,omitempty"`
}

// RoleReference identifies a direct assignment or a scoped role definition.
// UserID is zero for a scoped definition with no current assignees.
type RoleReference struct {
	UserID          int64  `json:"userId,omitempty"`
	ScopeRole       string `json:"scopeRole,omitempty"`
	Cluster         string `json:"cluster,omitempty"`
	Namespace       string `json:"namespace,omitempty"`
	Server          string `json:"server,omitempty"`
	RegistrationUID string `json:"registrationUid,omitempty"`
	NamespaceUID    string `json:"namespaceUid,omitempty"`
	ServerUID       string `json:"serverUid,omitempty"`
}

// ServerRoleChange describes one explicit operation in the role library.
type ServerRoleChange struct {
	Operation string               `json:"operation"`
	Name      string               `json:"name,omitempty"`
	Grants    []serveraccess.Grant `json:"grants,omitempty"`
}

// ServerRoleImpact includes assignments reached without contacting clusters.
// A scope reference can cover future workloads or an unavailable inventory.
type ServerRoleImpact struct {
	Before     *LiveServerRole `json:"before"`
	After      *LiveServerRole `json:"after"`
	References []RoleReference `json:"references"`
}

var (
	// ErrAccessChange means a proposed change is invalid for the target.
	ErrAccessChange = errors.New("invalid access change")
	// ErrAccessConflict means the policy or its references require a new preview.
	ErrAccessConflict = errors.New("access policy changed or is in use")
	roleIDPattern     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

type roleScanner interface{ Scan(...any) error }

func readRole(row roleScanner, extra ...any) (*LiveServerRole, error) {
	var r LiveServerRole
	var raw string
	var retired int
	fields := []any{&r.ID, &r.Name, &raw, &retired, &r.TemplateIdentity, &r.Revision}
	if err := row.Scan(append(fields, extra...)...); err != nil {
		return nil, fmt.Errorf("read role: %w", err)
	}
	r.Retired = retired != 0
	if err := json.Unmarshal([]byte(raw), &r.Grants); err != nil {
		return nil, fmt.Errorf("decode server role %s: %w", r.ID, err)
	}
	return &r, nil
}

const serverRoleColumns = "id,name,grants,retired,template_identity,revision"

// ServerRoleOnTarget includes shared definitions and those owned by exactly
// this live registration, namespace and GameServer generation, in that order.
const ServerRoleOnTarget = "(target_server_uid='' OR (target_registration_uid=? AND target_namespace_uid=? AND target_server_uid=?))"

// Include dangling references too. Older SQLite installations may not enforce
// foreign keys, and a deleted identifier must never reactivate a prior grant.
const referencedServerRoleIDs = `
	SELECT role_id FROM server_access_member_roles
	UNION ALL SELECT server_role_id FROM workload_role_inheritance
	UNION ALL SELECT subject_role FROM access_blocks WHERE subject_role IS NOT NULL
	UNION ALL SELECT role_id FROM access_template_role_permissions
	UNION ALL SELECT base_id FROM access_template_contributions`

// ServerRoles returns live and retired roles for the primary-admin library.
func ServerRoles(ctx context.Context, q Reader) ([]LiveServerRole, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+serverRoleColumns+", id IN ("+referencedServerRoleIDs+") FROM server_access_roles WHERE target_server_uid='' ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list server roles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []LiveServerRole{}
	for rows.Next() {
		var linked bool
		r, err := readRole(rows, &linked)
		if err != nil {
			return nil, fmt.Errorf("scan server role: %w", err)
		}
		deletable := !linked && roleIDPattern.MatchString(r.ID) && !serveraccess.IsBaseRole(r.ID) && r.TemplateIdentity == ""
		r.Deletable = &deletable
		out = append(out, *r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate server roles: %w", err)
	}
	return out, nil
}

// PublishedTemplateGrants lists the panel's reviewed definitions. Dispatch
// additionally checks the effective definition on each matching installation.
func PublishedTemplateGrants(ctx context.Context, q Reader) ([]serveraccess.Grant, error) {
	rows, err := q.QueryContext(ctx, `SELECT template_identity,permission_id,definition,grant_json
		FROM access_template_permissions ORDER BY template_identity,permission_id`)
	if err != nil {
		return nil, fmt.Errorf("list published permissions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	grants := []serveraccess.Grant{}
	for rows.Next() {
		var ref serveraccess.PermissionReference
		var raw string
		if err := rows.Scan(&ref.Template, &ref.ID, &ref.Definition, &raw); err != nil {
			return nil, fmt.Errorf("read published permission: %w", err)
		}
		g, err := DecodePublishedGrant(ref, raw)
		if err != nil {
			return nil, fmt.Errorf("decode published permission: %w", err)
		}
		grants = append(grants, g)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate published permissions: %w", err)
	}
	return grants, nil
}

// PublishedRoleGrants lists conditional grants, separately from a role's editable
// definition. A permission added to the same base by two sources grants it once.
func PublishedRoleGrants(ctx context.Context, q Reader) (map[string][]serveraccess.Grant, error) {
	rows, err := q.QueryContext(ctx, `SELECT links.role_id, p.template_identity, p.permission_id, p.definition, p.grant_json
		FROM (
			SELECT role_id,template_identity,permission_id FROM access_template_role_permissions
			UNION
			SELECT base_id,template_identity,permission_id FROM access_template_contributions
		) links JOIN access_template_permissions p ON p.template_identity=links.template_identity AND p.permission_id=links.permission_id
		ORDER BY links.role_id,p.template_identity,p.permission_id`)
	if err != nil {
		return nil, fmt.Errorf("list published role grants: %w", err)
	}
	defer func() { _ = rows.Close() }()
	byRole := map[string][]serveraccess.Grant{}
	for rows.Next() {
		var role, raw string
		var ref serveraccess.PermissionReference
		if err := rows.Scan(&role, &ref.Template, &ref.ID, &ref.Definition, &raw); err != nil {
			return nil, fmt.Errorf("read published role grant: %w", err)
		}
		grant, err := DecodePublishedGrant(ref, raw)
		if err != nil {
			return nil, fmt.Errorf("decode published role grant: %w", err)
		}
		byRole[role] = append(byRole[role], grant)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate published role grants: %w", err)
	}
	return byRole, nil
}

// DecodePublishedGrant restores the trusted publication identity from SQL.
func DecodePublishedGrant(ref serveraccess.PermissionReference, raw string) (serveraccess.Grant, error) {
	var g serveraccess.Grant
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return g, fmt.Errorf("decode published permission: %w", err)
	}
	if g.TemplatePermission != nil {
		return g, fmt.Errorf("nested permission reference in approval %s", ref.ID)
	}
	g.TemplatePermission = &ref
	if err := serveraccess.ValidateGrant(g); err != nil {
		return g, fmt.Errorf("validate published permission %s: %w", ref.ID, err)
	}
	return g, nil
}

// ValidateRoleGrants checks canonical grants and their reviewed template definitions.
func ValidateRoleGrants(ctx context.Context, q Reader, before, grants []serveraccess.Grant) error {
	seenActions := map[string]bool{}
	seenPermissions := map[[2]string]bool{}
	previous := make(map[serveraccess.PermissionReference]serveraccess.Grant)
	for _, old := range before {
		if old.TemplatePermission != nil {
			previous[*old.TemplatePermission] = old
		}
	}
	var approved map[serveraccess.PermissionReference]serveraccess.Grant
	for _, g := range grants {
		if err := serveraccess.ValidateGrant(g); err != nil {
			return fmt.Errorf("%w: %w", ErrAccessChange, err)
		}
		ref := g.TemplatePermission
		if ref == nil {
			if seenActions[g.Action] {
				return ErrAccessChange
			}
			seenActions[g.Action] = true
			continue
		}
		key := [2]string{ref.Template, ref.ID}
		if seenPermissions[key] {
			return ErrAccessChange
		}
		seenPermissions[key] = true
		// A withdrawn reference can stay dormant on an unrelated role edit.
		if old, ok := previous[*ref]; ok && old.Action == g.Action && slices.Equal(old.Selectors, g.Selectors) {
			continue
		}
		if approved == nil {
			definitions, err := PublishedTemplateGrants(ctx, q)
			if err != nil {
				return fmt.Errorf("validate template permissions: %w", err)
			}
			approved = make(map[serveraccess.PermissionReference]serveraccess.Grant, len(definitions))
			for _, d := range definitions {
				approved[*d.TemplatePermission] = d
			}
		}
		published, ok := approved[*ref]
		if !ok || published.Action != g.Action || slices.ContainsFunc(g.Selectors, func(s serveraccess.Selector) bool {
			return !published.Covers(s)
		}) {
			return ErrAccessChange
		}
	}
	return nil
}

func roleReferences(ctx context.Context, q Reader, id string) ([]RoleReference, error) {
	// Reference rows still prevent deletion when a legacy SQLite database
	// has lost the parent membership. Only its display fields are optional.
	rows, err := q.QueryContext(ctx, `SELECT r.user_id,'',COALESCE(m.cluster,''),COALESCE(m.namespace,''),COALESCE(m.server_name,''),r.registration_uid,r.namespace_uid,r.server_uid
		FROM server_access_member_roles r LEFT JOIN server_access_memberships m ON m.user_id=r.user_id
		AND m.registration_uid=r.registration_uid AND m.namespace_uid=r.namespace_uid AND m.server_uid=r.server_uid
		WHERE r.role_id=?
		UNION ALL
		SELECT COALESCE(b.user_id,0),i.role_name,COALESCE(b.cluster,''),COALESCE(b.namespace,''),'',
		  COALESCE(b.registration_uid,''),COALESCE(b.namespace_uid,''),''
		FROM workload_role_inheritance i LEFT JOIN user_role_bindings b ON b.role_name=i.role_name AND b.binding_kind='workload'
		WHERE i.server_role_id=? ORDER BY 2,1,3,4,5,6,7,8`, id, id)
	if err != nil {
		return nil, fmt.Errorf("load role references: %w", err)
	}
	defer func() { _ = rows.Close() }()
	result := []RoleReference{}
	for rows.Next() {
		var r RoleReference
		if err := rows.Scan(&r.UserID, &r.ScopeRole, &r.Cluster, &r.Namespace, &r.Server, &r.RegistrationUID, &r.NamespaceUID, &r.ServerUID); err != nil {
			return nil, fmt.Errorf("read role reference: %w", err)
		}
		result = append(result, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate role references: %w", err)
	}
	return result, nil
}

// PreviewServerRole resolves the candidate and all SQL references from one
// policy snapshot. Before is nil for creation, After is nil for deletion.
func PreviewServerRole(ctx context.Context, q Reader, id string, change ServerRoleChange) (ServerRoleImpact, error) {
	var impact ServerRoleImpact
	if !roleIDPattern.MatchString(id) {
		return impact, ErrAccessChange
	}
	role, err := readRole(q.QueryRowContext(ctx, "SELECT "+serverRoleColumns+" FROM server_access_roles WHERE id=? AND target_server_uid=''", id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return impact, fmt.Errorf("read role for preview: %w", err)
	}
	impact.Before = role
	if (role == nil) != (change.Operation == "create") || (role != nil && role.TemplateIdentity != "") {
		return impact, ErrAccessConflict
	}
	if (change.Operation == "retire" || change.Operation == "delete") &&
		(serveraccess.IsBaseRole(id) || change.Name != "" || len(change.Grants) != 0) {
		return impact, ErrAccessChange
	}
	impact.References, err = roleReferences(ctx, q, id)
	if err != nil {
		return impact, fmt.Errorf("preview role references: %w", err)
	}
	// SQLite can retain references without a parent. Reusing that ID would
	// silently activate grants for the previous role's direct or fleet users.
	if role == nil || change.Operation == "delete" {
		var linked bool
		if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ("+referencedServerRoleIDs+") refs WHERE refs.role_id=?)", id).Scan(&linked); err != nil {
			return impact, fmt.Errorf("check server role policy references: %w", err)
		}
		if len(impact.References) != 0 || linked {
			return impact, ErrAccessConflict
		}
	}
	var next LiveServerRole
	if role != nil {
		next = *role
	}
	next.ID = id
	next.Revision++
	switch change.Operation {
	case "create", "edit":
		if role == nil {
			var used int
			if err := q.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM deleted_server_role_ids WHERE id=?) + (SELECT COUNT(*) FROM server_access_roles WHERE id=?)", id, id).Scan(&used); err != nil {
				return impact, fmt.Errorf("check deleted role ID: %w", err)
			}
			if used != 0 {
				return impact, ErrAccessConflict
			}
		}
		if (change.Operation == "create" && serveraccess.IsBaseRole(id)) ||
			strings.TrimSpace(change.Name) == "" || len([]rune(change.Name)) > 128 {
			return impact, ErrAccessChange
		}
		if err := ValidateRoleGrants(ctx, q, next.Grants, change.Grants); err != nil {
			return impact, fmt.Errorf("validate proposed role grants: %w", err)
		}
		next.Name = change.Name
		next.Grants = change.Grants
	case "retire", "delete":
		if change.Operation == "delete" {
			return impact, nil
		}
		if next.Retired {
			return impact, ErrAccessConflict
		}
		next.Retired = true
	default:
		return impact, ErrAccessChange
	}
	impact.After = &next
	return impact, nil
}

// WriteServerRole writes a preview recomputed under the user-management lock.
// The caller appends the audit event and commits in the same transaction.
func WriteServerRole(ctx context.Context, tx *sql.Tx, impact ServerRoleImpact) error {
	var err error
	if impact.After == nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO deleted_server_role_ids(id) VALUES (?)", impact.Before.ID); err != nil {
			return fmt.Errorf("reserve deleted role ID: %w", err)
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM server_access_roles WHERE id=?", impact.Before.ID)
	} else {
		r := impact.After
		grants, encodeErr := json.Marshal(r.Grants)
		if encodeErr != nil {
			return fmt.Errorf("encode edited grants: %w", encodeErr)
		}
		retired := 0
		if r.Retired {
			retired = 1
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO server_access_roles(id,name,grants,retired,revision) VALUES (?,?,?,?,?)
			ON CONFLICT (id) DO UPDATE SET name=excluded.name,grants=excluded.grants,retired=excluded.retired,revision=excluded.revision`,
			r.ID, r.Name, string(grants), retired, r.Revision)
	}
	if err != nil {
		return fmt.Errorf("write server role: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1"); err != nil {
		return fmt.Errorf("advance server role revision: %w", err)
	}
	return nil
}
