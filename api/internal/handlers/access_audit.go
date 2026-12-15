package handlers

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func commitPolicyChange(r *http.Request, tx *sql.Tx, auditor *audit.Auditor, actor *auth.User, target string, status int, operation, id string, details map[string]any) error {
	name := actor.Username
	if name == "" {
		if err := tx.QueryRowContext(r.Context(), "SELECT username FROM users WHERE id=?", actor.ID).Scan(&name); err != nil {
			return fmt.Errorf("read policy actor: %w", err)
		}
	}
	details["actorId"] = actor.ID
	details["operation"] = operation
	details["operationId"] = id
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("encode policy audit details: %w", err)
	}
	return auditor.CommitChange(r.Context(), tx, audit.Event{Actor: name, Method: r.Method, Path: r.URL.Path,
		Target: target, Status: status, Reason: string(raw)})
}

func targetScope(t access.Target) scope.WorkloadIdentity {
	return scope.WorkloadIdentity{Cluster: t.Cluster, RegistrationUID: t.RegistrationUID, Namespace: t.Namespace, NamespaceUID: t.NamespaceUID}
}

type primaryAssignment struct {
	Role        string                                    `json:"roleId"`
	Source      string                                    `json:"roleSource"`
	Permissions map[string]map[string]map[string]struct{} `json:"effectivePermissions"`
	Selections  panelChoiceSet                            `json:"selections,omitempty"`
}

func readPrimaryAssignment(ctx context.Context, q db.Reader, id int64) (*primaryAssignment, error) {
	var a primaryAssignment
	if err := q.QueryRowContext(ctx, "SELECT role,role_source FROM users WHERE id=?", id).Scan(&a.Role, &a.Source); err != nil {
		return nil, fmt.Errorf("read primary assignment: %w", err)
	}
	var err error
	a.Permissions, err = auth.LoadPrimaryPerms(ctx, q, id)
	if err == nil {
		a.Selections, err = readTargetSelections(ctx, q, a.Role)
	}
	return &a, err
}

func (h *userHandler) commitPrimary(r *http.Request, tx *sql.Tx, actor *auth.User, id int64, status int, operation string, before, after *primaryAssignment) error {
	return commitPolicyChange(r, tx, h.auditor, actor, strconv.FormatInt(id, 10), status, operation, rand.Text(),
		map[string]any{"subjectId": id, "scope": "primary", "before": before, "after": after})
}

type panelRoleAssignment struct {
	Subject int64                  `json:"subjectId"`
	Kind    string                 `json:"kind"`
	Scope   scope.WorkloadIdentity `json:"scope"`
}

func panelRoleAssignments(ctx context.Context, tx *sql.Tx, name string) ([]panelRoleAssignment, error) {
	rows, err := tx.QueryContext(ctx, `SELECT user_id,binding_kind,cluster,namespace,registration_uid,namespace_uid
		FROM user_role_bindings WHERE role_name=? AND binding_kind IN ('primary','workload') ORDER BY user_id,cluster,namespace,binding_kind,registration_uid,namespace_uid`, name)
	if err != nil {
		return nil, fmt.Errorf("read panel role assignees: %w", err)
	}
	defer func() { _ = rows.Close() }()
	refs := []panelRoleAssignment{}
	for rows.Next() {
		var ref panelRoleAssignment
		if err := rows.Scan(&ref.Subject, &ref.Kind, &ref.Scope.Cluster, &ref.Scope.Namespace, &ref.Scope.RegistrationUID, &ref.Scope.NamespaceUID); err != nil {
			return nil, fmt.Errorf("scan panel role assignee: %w", err)
		}
		refs = append(refs, ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate panel role assignees: %w", err)
	}
	return refs, nil
}

func (h *roleHandler) commitPanelRole(r *http.Request, tx *sql.Tx, actor *auth.User, name string, status int, operation string, before, after *workloadRole) error {
	refs, err := panelRoleAssignments(r.Context(), tx, name)
	if err != nil {
		return err
	}
	return commitPolicyChange(r, tx, h.auditor, actor, name, status, operation, rand.Text(),
		map[string]any{"roleId": name, "before": before, "after": after, "assignments": refs})
}
