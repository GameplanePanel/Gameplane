package rbac

import (
	"context"
	"fmt"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

// RegistrationCollection is the explicit selection for all current and future
// panel registrations. An omitted selection on a granular key is inactive.
const RegistrationCollection = "collection"

// RegistrationSelectionKey reports which installation-wide keys accept generation UIDs.
func RegistrationSelectionKey(key string) bool {
	switch key {
	case "cluster:registrations:read", "cluster:remove", "cluster:configureGateway", "cluster:replaceKubeconfig", "cluster:issueKubeconfig", "cluster:joinNode":
		return true
	}
	return false
}

// RegistrationPolicy contains the current logical primary assignment only.
type RegistrationPolicy struct {
	admin, broad, readOnly bool
	selections             map[string]map[string]bool
}

// ReadRegistrationPolicy loads redacted registration and mutation selectors from one database view.
func ReadRegistrationPolicy(ctx context.Context, q db.Reader, id int64) (RegistrationPolicy, error) {
	p := RegistrationPolicy{selections: map[string]map[string]bool{}}
	if _, sftp := auth.SFTPCallerFromContext(ctx); sftp {
		return p, nil
	}
	_, p.readOnly = auth.MCPTokenFromContext(ctx)
	rows, err := q.QueryContext(ctx, `SELECT u.role,r.builtin,p.permission,COALESCE(t.target_uid,'') FROM users u
 JOIN user_role_bindings b ON b.user_id=u.id AND b.role_name=u.role AND b.binding_kind='primary' AND b.cluster='local' AND b.namespace='*'
 JOIN roles r ON r.name=u.role JOIN role_permissions p ON p.role_name=r.name
 LEFT JOIN workload_permission_targets t ON t.role_name=r.name AND t.permission=p.permission
 WHERE u.id=? AND u.suspended=0 AND NOT EXISTS (SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)
 AND (p.permission='*' OR p.permission LIKE 'cluster:%')`, id)
	if err != nil {
		return p, fmt.Errorf("read registration policy: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var role, key, uid string
		var builtin int
		if err := rows.Scan(&role, &builtin, &key, &uid); err != nil {
			return p, fmt.Errorf("scan registration policy selection: %w", err)
		}
		if key == "*" && role == "admin" && builtin == 1 {
			p.admin = true
		}
		if key == "cluster:manage" {
			p.broad = true
		}
		if p.selections[key] == nil {
			p.selections[key] = map[string]bool{}
		}
		if uid != "" {
			p.selections[key][uid] = true
		}
	}
	if err := rows.Err(); err != nil {
		return p, fmt.Errorf("iterate registration policy selections: %w", err)
	}
	return p, nil
}

func (p RegistrationPolicy) has(key, uid string) bool {
	if uid == "" || p.readOnly && key != "cluster:registrations:read" || !RegistrationSelectionKey(key) && key != "cluster:register" {
		return false
	}
	if p.admin || p.broad {
		return true
	}
	selected := p.selections[key]
	if key == "cluster:register" {
		return selected != nil
	}
	return selected[RegistrationCollection] || selected[uid]
}

// Allows enforces a view of the same registration (or the entire collection on register).
func (p RegistrationPolicy) Allows(key, uid string) bool {
	if key == "cluster:register" {
		uid = RegistrationCollection
	}
	return p.has("cluster:registrations:read", uid) && p.has(key, uid)
}

func registrationRoute(method, path string) (key, name string) {
	p := strings.Split(strings.Trim(path, "/"), "/")
	if len(p) == 2 && p[0] == "cluster" && method == "POST" {
		switch p[1] {
		case "nodes:join":
			return "cluster:joinNode", ""
		case "kubeconfig":
			return "cluster:issueKubeconfig", ""
		}
	}
	if len(p) == 0 || p[0] != "clusters" {
		return "", ""
	}
	if len(p) == 1 && method == "POST" {
		return "cluster:register", ""
	}
	if len(p) == 2 && p[1] != "" && method == "DELETE" {
		return "cluster:remove", p[1]
	}
	if len(p) == 3 && p[1] != "" {
		switch {
		case p[2] == "gateway" && (method == "PUT" || method == "DELETE"):
			return "cluster:configureGateway", p[1]
		case p[2] == "kubeconfig" && method == "PUT":
			return "cluster:replaceKubeconfig", p[1]
		}
	}
	return "", ""
}
