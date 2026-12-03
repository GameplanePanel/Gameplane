package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/GameplanePanel/gameplane/gp-module/pkg/serveraccess"
)

// LiveServerRole is the current definition. Assignments hold only its ID.
type LiveServerRole struct {
	serveraccess.Role
	Retired          bool   `json:"retired"`
	Revision         int64  `json:"revision"`
	TemplateIdentity string `json:"templateIdentity,omitempty"`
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

func readRole(row roleScanner) (*LiveServerRole, error) {
	var r LiveServerRole
	var raw string
	var retired int
	if err := row.Scan(&r.ID, &r.Name, &raw, &retired, &r.TemplateIdentity, &r.Revision); err != nil {
		return nil, fmt.Errorf("read role: %w", err)
	}
	r.Retired = retired != 0
	if err := json.Unmarshal([]byte(raw), &r.Grants); err != nil {
		return nil, fmt.Errorf("decode server role %s: %w", r.ID, err)
	}
	return &r, nil
}

const serverRoleColumns = "id,name,grants,retired,template_identity,revision"

// ServerRoles returns live and retired roles for the primary-admin library.
func ServerRoles(ctx context.Context, q Reader) ([]LiveServerRole, error) {
	rows, err := q.QueryContext(ctx, "SELECT "+serverRoleColumns+" FROM server_access_roles ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list server roles: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []LiveServerRole{}
	for rows.Next() {
		r, err := readRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

func roleReferences(ctx context.Context, q Reader, id string) ([]RoleReference, error) {
	rows, err := q.QueryContext(ctx, `SELECT m.user_id,'',m.cluster,m.namespace,m.server_name,m.registration_uid,m.namespace_uid,m.server_uid
		FROM server_access_member_roles r JOIN server_access_memberships m ON m.user_id=r.user_id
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
	return result, rows.Err()
}

// PreviewServerRole resolves the candidate and all SQL references from one
// policy snapshot. Before is nil for creation, After is nil for deletion.
func PreviewServerRole(ctx context.Context, q Reader, id string, change ServerRoleChange) (ServerRoleImpact, error) {
	var impact ServerRoleImpact
	if !roleIDPattern.MatchString(id) {
		return impact, ErrAccessChange
	}
	role, err := readRole(q.QueryRowContext(ctx, "SELECT "+serverRoleColumns+" FROM server_access_roles WHERE id=?", id))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return impact, err
	}
	impact.Before = role
	if (role == nil) != (change.Operation == "create") || (role != nil && role.TemplateIdentity != "") {
		return impact, ErrAccessConflict
	}
	impact.References, err = roleReferences(ctx, q, id)
	if err != nil {
		return impact, err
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
			if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM deleted_server_role_ids WHERE id=?", id).Scan(&used); err != nil {
				return impact, fmt.Errorf("check deleted role ID: %w", err)
			}
			if used != 0 {
				return impact, ErrAccessConflict
			}
		}
		if (change.Operation == "create" && serveraccess.IsBaseRole(id)) || next.Retired ||
			strings.TrimSpace(change.Name) == "" || len([]rune(change.Name)) > 128 || len(change.Grants) > len(serveraccess.Catalog()) {
			return impact, ErrAccessChange
		}
		seen := make(map[string]bool, len(change.Grants))
		for _, g := range change.Grants {
			if err := serveraccess.ValidateGrant(g); err != nil || seen[g.Action] {
				return impact, fmt.Errorf("%w: invalid or duplicate grant %s", ErrAccessChange, g.Action)
			}
			seen[g.Action] = true
		}
		next.Name = change.Name
		next.Grants = change.Grants
	case "retire", "delete":
		if serveraccess.IsBaseRole(id) || change.Name != "" || len(change.Grants) != 0 {
			return impact, ErrAccessChange
		}
		if change.Operation == "delete" {
			var blocks int
			if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM access_blocks WHERE subject_role=?", id).Scan(&blocks); err != nil {
				return impact, fmt.Errorf("check role Blocks: %w", err)
			}
			if len(impact.References) != 0 || blocks != 0 {
				return impact, ErrAccessConflict
			}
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
	switch {
	case impact.After == nil:
		if _, err := tx.ExecContext(ctx, "INSERT INTO deleted_server_role_ids(id) VALUES (?)", impact.Before.ID); err != nil {
			return fmt.Errorf("reserve deleted role ID: %w", err)
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM server_access_roles WHERE id=?", impact.Before.ID)
	default:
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
	_, err = tx.ExecContext(ctx, "UPDATE access_reset_state SET revision=revision+1 WHERE id=1")
	return err
}
