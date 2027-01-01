package handlers

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type bindingDTO struct {
	RoleName        string `json:"roleName"`
	Namespace       string `json:"namespace"`
	Cluster         string `json:"cluster"`
	Kind            string `json:"kind"`
	RegistrationUID string `json:"registrationUid,omitempty"`
	NamespaceUID    string `json:"namespaceUid,omitempty"`
}

type addBindingReq struct {
	ReviewID    string `json:"reviewId,omitempty"`
	RoleName    string `json:"roleName"`
	Namespace   string `json:"namespace"`
	Cluster     string `json:"cluster"`
	Kind        string `json:"kind,omitempty"`
	ReplaceRole string `json:"replaceRole,omitempty"`
	Rebind      bool   `json:"rebind,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Preview     string `json:"preview,omitempty"`
}

func (h *userHandler) listBindings(w http.ResponseWriter, req *http.Request) {
	subject, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil || subject <= 0 {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	u := auth.UserFromContext(req.Context())
	if u == nil {
		workloadError(w, req, errScopeDenied)
		return
	}
	ctx := req.Context()
	var live map[scope.WorkloadIdentity]scope.WorkloadIdentity
	var verified map[scope.WorkloadIdentity]bool
	if !u.Can("users:read", false, "", "") {
		verified, err = h.verifyCaller(ctx, u.ID)
		if err != nil {
			workloadError(w, req, err)
			return
		}
		candidates, err := readScopeBindings(ctx, h.db.DB, scope.WorkloadIdentity{}, subject)
		if err != nil {
			workloadError(w, req, err)
			return
		}
		visible := candidates[:0]
		for _, row := range candidates {
			if u.Can("bindings:read", true, row.Cluster, row.Namespace) {
				visible = append(visible, row)
			}
		}
		resolver, _ := h.clusters.(scope.WorkloadResolver)
		live = bindingTargets(ctx, resolver, visible)
	}
	tx, err := h.db.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: true})
	if err != nil {
		workloadError(w, req, fmt.Errorf("begin account bindings read: %w", err))
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(ctx, tx, u.ID, verified)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	historical := u.Can("users:read", false, "", "") && actor.user.Can("users:read", false, "", "")
	if !historical && !actor.hasBindingView() {
		workloadError(w, req, errScopeDenied)
		return
	}
	rows, err := tx.QueryContext(ctx, `SELECT b.role_name,b.namespace,b.cluster,b.binding_kind,b.registration_uid,b.namespace_uid
		FROM user_role_bindings b JOIN users u ON u.id=b.user_id
		WHERE b.user_id=? AND (b.binding_kind='workload' OR (b.binding_kind='primary' AND b.role_name=u.role AND b.cluster='local' AND b.namespace='*'))
		ORDER BY b.cluster,b.namespace,b.binding_kind,b.role_name`, subject)
	if err != nil {
		httperr.Write(w, req, fmt.Errorf("list account bindings: %w", err))
		return
	}
	defer func() { _ = rows.Close() }()
	out := []bindingDTO{}
	for rows.Next() {
		var b bindingDTO
		if err := rows.Scan(&b.RoleName, &b.Namespace, &b.Cluster, &b.Kind, &b.RegistrationUID, &b.NamespaceUID); err != nil {
			httperr.Write(w, req, fmt.Errorf("scan account binding: %w", err))
			return
		}
		id := b.identity()
		if historical || b.Kind == "workload" && id.Verified() && live[id] == id && actor.can(id, "bindings:read") {
			out = append(out, b)
		}
	}
	if err := rows.Err(); err != nil {
		httperr.Write(w, req, fmt.Errorf("iterate account bindings: %w", err))
		return
	}
	writeJSON(w, out)
}

func (a scopeActor) hasBindingView() bool {
	if a.user.Can("bindings:read", true, scope.DefaultCluster, "*") {
		return true
	}
	for _, g := range a.grants {
		if a.verified[g.Scope] && slices.Contains(g.Permissions, "bindings:read") {
			return true
		}
	}
	return false
}

func (b bindingDTO) identity() scope.WorkloadIdentity {
	return scope.WorkloadIdentity{Cluster: b.Cluster, Namespace: b.Namespace, RegistrationUID: b.RegistrationUID, NamespaceUID: b.NamespaceUID}
}

func (h *userHandler) addBinding(w http.ResponseWriter, r *http.Request) {
	h.bindingRequest(w, r, false)
}
func (h *userHandler) deleteBinding(w http.ResponseWriter, r *http.Request) {
	h.bindingRequest(w, r, false)
}
func (h *userHandler) previewBinding(w http.ResponseWriter, r *http.Request) {
	h.bindingRequest(w, r, true)
}

func (h *userHandler) bindingRequest(w http.ResponseWriter, req *http.Request, previewOnly bool) {
	subject, err := strconv.ParseInt(chi.URLParam(req, "id"), 10, 64)
	if err != nil || subject <= 0 {
		httperr.WriteMessage(w, req, messages.New("server.users.bad_id", nil))
		return
	}
	var body addBindingReq
	if req.Method == http.MethodDelete {
		body = addBindingReq{RoleName: chi.URLParam(req, "role"), Cluster: req.URL.Query().Get("cluster"),
			Namespace: chi.URLParam(req, "namespace"), Kind: req.URL.Query().Get("kind"), Operation: "revoke", Preview: req.URL.Query().Get("preview")}
	} else if !decodeAccessRequest(w, req, &body) {
		return
	}
	if body.Cluster == "" {
		body.Cluster = scope.DefaultCluster
	}
	if body.Namespace != "*" && !scope.Allowed(body.Namespace) {
		httperr.WriteMessage(w, req, messages.New("server.common.namespace_not_permitted", nil))
		return
	}
	if body.Operation == "" {
		body.Operation = "assign"
	}
	if (body.Operation != "assign" && body.Operation != "revoke") || (body.Kind != "" && body.Kind != "workload") || body.RoleName == "" ||
		(body.ReplaceRole != "" && (body.ReplaceRole == body.RoleName || body.Operation != "assign")) ||
		(body.Rebind && body.Operation != "assign") ||
		(!previewOnly && req.Method == http.MethodPost && body.Operation != "assign") {
		httperr.WriteMessage(w, req, messages.New("server.bad_request", nil))
		return
	}
	actor := auth.UserFromContext(req.Context())
	if actor == nil || !((scopeActor{user: actor}).mayBind(scope.WorkloadIdentity{Cluster: body.Cluster, Namespace: body.Namespace}, "bindings:"+body.Operation)) {
		workloadError(w, req, errScopeDenied)
		return
	}
	resolver, ok := h.clusters.(scope.WorkloadResolver)
	if !ok {
		workloadError(w, req, errScopeChanged)
		return
	}
	scopeID, err := resolveReviewedScope(req.Context(), resolver, body.Cluster, body.Namespace)
	offline := errors.Is(err, errWorkloadUnreachable) && body.Operation == "revoke" && actor.IsPrimaryAdmin()
	if offline {
		// Removal only: the stored identity is enough, so an unreachable cluster must not block it.
		scopeID, err = h.storedBindingScope(req.Context(), subject, body.RoleName, body.Cluster, body.Namespace)
	}
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if body.Operation == "assign" {
		proposed, err := readWorkloadRole(req.Context(), h.db.DB, body.RoleName)
		if err != nil {
			workloadError(w, req, err)
			return
		}
		if err := h.verifyFleetChoices(req.Context(), scopeID, proposed.Selections); err != nil {
			workloadError(w, req, err)
			return
		}
	}
	verified, err := h.verifyCaller(req.Context(), actor.ID)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	inventory := inspectScope(req.Context(), scopeID)
	tx, err := h.db.BeginUserManagement(req.Context())
	if err != nil {
		workloadError(w, req, err)
		return
	}
	defer func() { _ = tx.Rollback() }()
	a, err := currentScopeActor(req.Context(), tx, actor.ID, verified)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if offline && !a.user.IsPrimaryAdmin() || !a.mayBind(scopeID, "bindings:"+body.Operation) || body.ReplaceRole != "" && !a.mayBind(scopeID, "bindings:revoke") || actor.ID == subject && !a.user.IsPrimaryAdmin() {
		workloadError(w, req, errScopeDenied)
		return
	}
	if body.Rebind && !a.user.IsPrimaryAdmin() {
		workloadError(w, req, errScopeDenied)
		return
	}
	protected, err := userIsPrivileged(req.Context(), tx, subject)
	if err != nil {
		httperr.Write(w, req, err)
		return
	}
	if exists, err := userExists(req.Context(), tx, subject); err != nil {
		workloadError(w, req, err)
		return
	} else if !exists || (protected && !a.user.IsPrimaryAdmin()) {
		httperr.WriteMessage(w, req, messages.New("server.common.user_not_found", nil))
		return
	}
	change, err := h.prepareBinding(req.Context(), tx, a, subject, scopeID, body)
	if err != nil {
		workloadError(w, req, err)
		return
	}
	prior := change.Remove
	if change.PriorScope != nil && *change.PriorScope != scopeID {
		prior = nil
	}
	proposal := change
	change.scopeImpact, err = applyScopePreview(req.Context(), tx, a, inventory, prior, change.Add,
		[]scopeAssignee{{UserID: subject, Scope: scopeID}}, previewOnly, change.apply)
	if err == nil {
		change.Preview, err = scopeReview(req.Context(), tx, a.user.ID, []any{"binding", proposal}, inventory, change.scopeImpact, previewOnly, body.Preview)
	}
	if err != nil {
		workloadError(w, req, err)
		return
	}
	if previewOnly {
		writeJSON(w, change)
		return
	}
	audit.Attribute(req.Context(), scopeID, "bindings:"+body.Operation, body.RoleName)
	if err := db.ResolveReview(req.Context(), tx, body.ReviewID, actor.ID, "assigned"); err != nil {
		writeAccessError(w, req, err)
		return
	}
	status := http.StatusCreated
	if body.Operation == "revoke" {
		status = http.StatusNoContent
	}
	if err := commitPolicyChange(req, tx, h.auditor, a.user, body.RoleName, status, "bindings:"+body.Operation, change.Preview, map[string]any{
		"subjectId": subject, "scope": scopeID, "priorScope": change.PriorScope, "reviewId": body.ReviewID,
		"before": change.Remove, "after": change.Add, "targets": change.auditTargets, "partial": inventory.partial, "future": change.Future,
	}); err != nil {
		workloadError(w, req, err)
		return
	}
	if body.Operation == "revoke" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSONCreated(w, bindingDTO{RoleName: body.RoleName, Namespace: scopeID.Namespace, Cluster: scopeID.Cluster, Kind: "workload", RegistrationUID: scopeID.RegistrationUID, NamespaceUID: scopeID.NamespaceUID})
}

// storedBindingScope reads the identity recorded with an existing workload binding, for removals while the cluster is unreachable.
func (h *userHandler) storedBindingScope(ctx context.Context, subject int64, role, cluster, namespace string) (scope.WorkloadIdentity, error) {
	id := scope.WorkloadIdentity{Cluster: cluster, Namespace: namespace}
	err := h.db.DB.QueryRowContext(ctx, `SELECT registration_uid,namespace_uid FROM user_role_bindings WHERE user_id=? AND role_name=? AND cluster=? AND namespace=? AND binding_kind='workload'`,
		subject, role, cluster, namespace).Scan(&id.RegistrationUID, &id.NamespaceUID)
	if errors.Is(err, sql.ErrNoRows) {
		return id, errScopeRoleMissing
	}
	if err != nil {
		return id, fmt.Errorf("read stored binding scope: %w", err)
	}
	return id, nil
}

type bindingChange struct {
	scopeImpact
	ReviewID   string                  `json:"reviewId,omitempty"`
	Subject    int64                   `json:"subjectId"`
	Actor      int64                   `json:"actorId"`
	Scope      scope.WorkloadIdentity  `json:"scope"`
	PriorScope *scope.WorkloadIdentity `json:"priorScope,omitempty"`
	Remove     *workloadRole           `json:"remove,omitempty"`
	Add        *workloadRole           `json:"add,omitempty"`
	Revision   int64                   `json:"revision"`
	Preview    string                  `json:"preview"`
}

func (h *userHandler) prepareBinding(ctx context.Context, tx *sql.Tx, a scopeActor, subject int64, id scope.WorkloadIdentity, req addBindingReq) (bindingChange, error) {
	c := bindingChange{Subject: subject, Actor: a.user.ID, Scope: id, ReviewID: req.ReviewID}
	if req.ReviewID != "" && req.Operation != "assign" {
		return c, db.ErrAccessChange
	}
	if err := db.CheckReplacement(ctx, tx, req.ReviewID, a.user.ID, subject, "supplemental", id.RegistrationUID, id.NamespaceUID, ""); err != nil {
		return c, err
	}
	if err := db.CheckScopeAssignmentGuards(ctx, tx, a.user.ID, subject, id.Cluster, id.Namespace, id.RegistrationUID, id.NamespaceUID, a.user.IsPrimaryAdmin()); err != nil {
		return c, err
	}
	if err := tx.QueryRowContext(ctx, "SELECT revision FROM access_reset_state WHERE id=1 AND active=1").Scan(&c.Revision); err != nil {
		return c, fmt.Errorf("load active policy: %w", err)
	}
	remove := req.ReplaceRole
	if req.Rebind && remove == "" {
		remove = req.RoleName
	}
	if req.Operation == "revoke" {
		remove = req.RoleName
	}
	if remove != "" {
		prior, err := readWorkloadRole(ctx, tx, remove)
		if err != nil {
			return c, err
		}
		var regUID, nsUID string
		err = tx.QueryRowContext(ctx, `SELECT registration_uid,namespace_uid FROM user_role_bindings WHERE user_id=? AND role_name=? AND cluster=? AND namespace=? AND binding_kind='workload'`, subject, remove, id.Cluster, id.Namespace).Scan(&regUID, &nsUID)
		if errors.Is(err, sql.ErrNoRows) {
			if id.Cluster == scope.DefaultCluster && id.Namespace == "*" && remove != "" {
				var primary int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_role_bindings WHERE user_id=? AND role_name=? AND binding_kind='primary'`, subject, remove).Scan(&primary); err != nil {
					return c, fmt.Errorf("check primary binding: %w", err)
				}
				if primary != 0 {
					return c, errPrimaryBinding
				}
			}
			return c, errScopeRoleMissing
		}
		if err != nil {
			return c, fmt.Errorf("read binding: %w", err)
		}
		priorID := scope.WorkloadIdentity{Cluster: id.Cluster, Namespace: id.Namespace, RegistrationUID: regUID, NamespaceUID: nsUID}
		if priorID != id && !req.Rebind || priorID == id && req.Rebind {
			return c, errScopeChanged
		}
		c.PriorScope = &priorID
		permitted, err := a.canConvey(ctx, tx, priorID, prior)
		if err != nil {
			return c, err
		}
		if !permitted {
			return c, errScopeDenied
		}
		c.Remove = &prior
	}
	if req.Operation == "assign" {
		next, err := readWorkloadRole(ctx, tx, req.RoleName)
		if err != nil {
			return c, err
		}
		if !next.assignable(id) {
			return c, errScopeEligibility
		}
		permitted, err := a.canConvey(ctx, tx, id, next)
		if err != nil {
			return c, err
		}
		if !permitted {
			return c, errScopeDenied
		}
		for _, r := range next.ServerRoles {
			if r.Retired {
				return c, errScopeRoleMissing
			}
		}
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_role_bindings WHERE user_id=? AND role_name=? AND cluster=? AND namespace=? AND binding_kind='workload'`, subject, next.Name, id.Cluster, id.Namespace).Scan(&n); err != nil {
			return c, fmt.Errorf("check duplicate binding: %w", err)
		}
		if n > 0 && (!req.Rebind || remove != next.Name) {
			return c, errScopeChanged
		}
		c.Add = &next
	}
	return c, nil
}

func policyDigest(value any) (string, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode policy preview: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (c bindingChange) apply(ctx context.Context, tx *sql.Tx) error {
	id := c.Scope
	if c.Remove != nil {
		prior := c.PriorScope
		res, err := tx.ExecContext(ctx, `DELETE FROM user_role_bindings WHERE user_id=? AND role_name=? AND cluster=? AND namespace=? AND binding_kind='workload' AND registration_uid=? AND namespace_uid=?`, c.Subject, c.Remove.Name, prior.Cluster, prior.Namespace, prior.RegistrationUID, prior.NamespaceUID)
		if err != nil {
			return fmt.Errorf("revoke workload binding: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("count revoked workload bindings: %w", err)
		}
		if n != 1 {
			return errScopeChanged
		}
	}
	if c.Add != nil {
		if _, err := tx.ExecContext(ctx, "UPDATE member_account_invitations SET token_hash=NULL, expires_at=0 WHERE user_id=?", c.Subject); err != nil {
			return fmt.Errorf("invalidate prior member setup link: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid,namespace_uid) VALUES (?,?,?,?,'workload',?,?)`, c.Subject, c.Add.Name, id.Cluster, id.Namespace, id.RegistrationUID, id.NamespaceUID); err != nil {
			return fmt.Errorf("assign workload binding: %w", err)
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE access_reset_state SET revision=revision+1 WHERE id=1`)
	if err != nil {
		return fmt.Errorf("advance workload policy revision: %w", err)
	}
	return nil
}
