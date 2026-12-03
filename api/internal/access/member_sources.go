package access

import (
	"context"
	"database/sql"
	"errors"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// MemberSource identifies an owner or an inherited membership on this UID.
type MemberSource struct {
	Username string `json:"username"`
	Role     string `json:"role,omitempty"`
	Scope    string `json:"scope"`
}

func (out *MemberOptions) readMemberSources(ctx context.Context, q db.Reader, actor Snapshot) error {
	t := actor.Target
	if t.OwnerID > 0 {
		var name string
		err := q.QueryRowContext(ctx, "SELECT username FROM users WHERE id=?", t.OwnerID).Scan(&name)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil {
			out.Owner = &MemberSource{Username: name, Scope: t.Name}
		}
	}
	out.Inherited = []MemberSource{}
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT u.id,u.username,r.id,r.name,b.namespace,r.template_identity FROM user_role_bindings b
		JOIN users u ON u.id=b.user_id AND u.suspended=0
		JOIN workload_role_inheritance i ON i.role_name=b.role_name
		JOIN server_access_roles r ON r.id=i.server_role_id
		LEFT JOIN workload_role_scopes rs ON rs.role_name=b.role_name
		WHERE b.binding_kind='workload' AND b.cluster=? AND b.registration_uid=?
		AND (b.namespace='*' AND b.namespace_uid='' OR b.namespace=? AND b.namespace_uid=?)
		AND (rs.role_name IS NULL OR rs.cluster=b.cluster AND rs.registration_uid=b.registration_uid AND
			(rs.namespace='*' OR rs.namespace=b.namespace AND rs.namespace_uid=b.namespace_uid))
		AND (r.template_identity='' OR r.template_identity=?)
		ORDER BY u.username,r.name,r.id,b.namespace`, t.Cluster, t.RegistrationUID, t.Namespace, t.NamespaceUID, t.Template)
	if err != nil {
		return err
	}
	type row struct {
		id                                        int64
		username, role, name, namespace, identity string
	}
	var records []row
	for rows.Next() {
		var record row
		if err = rows.Scan(&record.id, &record.username, &record.role, &record.name, &record.namespace, &record.identity); err != nil {
			break
		}
		records = append(records, record)
	}
	if err == nil {
		err = rows.Err()
	}
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, r := range records {
		if !actor.PrimaryAdmin && r.id != actor.UserID {
			rights, err := TransferSet(ctx, q, t, DirectAssignment{RoleIDs: []string{r.role}}, []string{r.role})
			if err != nil {
				return err
			}
			if !actor.CanTransfer(rights) {
				continue
			}
		}
		if r.identity != "" && !t.TemplateRoles[r.role] {
			continue
		}
		out.Inherited = append(out.Inherited, MemberSource{Username: r.username, Role: r.name, Scope: t.Cluster + "/" + r.namespace})
	}
	return nil
}
