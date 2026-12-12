package access

import (
	"context"
	"database/sql"
	"errors"
	"sort"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// MemberSource identifies an owner or an inherited membership on this UID.
type MemberSource struct {
	Username    string `json:"username"`
	Role        string `json:"role,omitempty"`
	Scope       string `json:"scope"`
	Kind        string `json:"kind,omitempty"`
	BindingRole string `json:"bindingRole,omitempty"`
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
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT u.id,u.username,r.id,r.name,b.namespace,r.template_identity,b.role_name FROM user_role_bindings b
		JOIN users u ON u.id=b.user_id AND u.suspended=0
		JOIN workload_role_inheritance i ON i.role_name=b.role_name
		JOIN server_access_roles r ON r.id=i.server_role_id
		LEFT JOIN workload_role_scopes rs ON rs.role_name=b.role_name
		WHERE r.target_server_uid='' AND b.binding_kind='workload' AND b.cluster=? AND b.registration_uid=?
		AND (b.namespace='*' AND b.namespace_uid='' OR b.namespace=? AND b.namespace_uid=?)
		AND (rs.role_name IS NULL OR rs.cluster=b.cluster AND rs.registration_uid=b.registration_uid AND
			(rs.namespace='*' OR rs.namespace=b.namespace AND rs.namespace_uid=b.namespace_uid))
		AND (r.template_identity='' OR r.template_identity=?)
		ORDER BY u.username,r.name,r.id,b.namespace`, t.Cluster, t.RegistrationUID, t.Namespace, t.NamespaceUID, t.Template)
	if err != nil {
		return err
	}
	type row struct {
		id                                                 int64
		username, role, name, namespace, identity, binding string
	}
	var records []row
	for rows.Next() {
		var record row
		if err = rows.Scan(&record.id, &record.username, &record.role, &record.name, &record.namespace, &record.identity, &record.binding); err != nil {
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
		out.Inherited = append(out.Inherited, MemberSource{Username: r.username, Role: r.name, BindingRole: r.binding, Kind: bindingSourceKind(r.namespace), Scope: t.Cluster + "/" + r.namespace})
	}
	return out.addFleetSources(ctx, q, actor)
}

func bindingSourceKind(namespace string) string {
	if namespace == "*" {
		return "cluster"
	}
	return "namespace"
}

// A fleet permission can supply server access without an inherited server role.
// These directory-level assignments are visible to the primary admin or their holder.
func (out *MemberOptions) addFleetSources(ctx context.Context, q db.Reader, actor Snapshot) error {
	t := actor.Target
	query := `SELECT u.username, r.name, r.builtin, b.binding_kind, b.namespace, p.permission
		FROM user_role_bindings b JOIN users u ON u.id=b.user_id AND u.suspended=0
		JOIN roles r ON r.name=b.role_name JOIN role_permissions p ON p.role_name=r.name
		LEFT JOIN workload_role_scopes rs ON rs.role_name=r.name
		WHERE ((b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*' AND u.role=r.name)
		OR (b.binding_kind='workload' AND b.cluster=? AND b.registration_uid=?
		AND ((b.namespace='*' AND b.namespace_uid='') OR (b.namespace=? AND b.namespace_uid=?))
		AND (rs.role_name IS NULL OR (rs.cluster=b.cluster AND rs.registration_uid=b.registration_uid
		AND (rs.namespace='*' OR (rs.namespace=b.namespace AND rs.namespace_uid=b.namespace_uid))))))`
	args := []any{t.Cluster, t.RegistrationUID, t.Namespace, t.NamespaceUID}
	if !actor.PrimaryAdmin {
		query += " AND u.id=?"
		args = append(args, actor.UserID)
	}
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	serverKeys := map[string]bool{"servers:inventory": true}
	for _, permission := range historical {
		serverKeys[permission] = true
	}
	type sourceKey struct{ username, kind, scope, role string }
	seen := map[sourceKey]bool{}
	for _, source := range out.Inherited {
		seen[sourceKey{source.Username, source.Kind, source.Scope, source.BindingRole}] = true
	}
	for rows.Next() {
		var username, role, kind, namespace, permission string
		var builtin int
		if err := rows.Scan(&username, &role, &builtin, &kind, &namespace, &permission); err != nil {
			return err
		}
		scope := t.Cluster + "/" + namespace
		if kind == "primary" {
			builtinAdmin := role == "admin" && builtin == 1 && permission == "*"
			localPermission := t.Cluster == "local" && serverKeys[permission]
			if !builtinAdmin && !localPermission {
				continue
			}
			kind, scope = "panel", "local/*"
		} else {
			if !serverKeys[permission] {
				continue
			}
			kind = bindingSourceKind(namespace)
		}
		key := sourceKey{username, kind, scope, role}
		if seen[key] {
			continue
		}
		seen[key] = true
		out.Inherited = append(out.Inherited, MemberSource{Username: username, Role: role, BindingRole: role, Kind: kind, Scope: scope})
	}
	sort.SliceStable(out.Inherited, func(i, j int) bool {
		a, b := out.Inherited[i], out.Inherited[j]
		if a.Username != b.Username {
			return a.Username < b.Username
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.BindingRole != b.BindingRole {
			return a.BindingRole < b.BindingRole
		}
		return a.Role < b.Role
	})
	return rows.Err()
}
