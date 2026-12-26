package handlers

import (
	"database/sql"
	"fmt"
	"net/http"
	"strconv"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

type scopedAuditEvent struct {
	ID        int64  `json:"id"`
	TS        string `json:"ts"`
	Method    string `json:"method"`
	Operation string `json:"operation"`
	Subject   string `json:"subject"`
	Status    int    `json:"status"`
}

func (h *userHandler) scopeAudit(w http.ResponseWriter, req *http.Request) {
	id, err := h.dutyTarget(req, "audit:scope:read")
	if err != nil {
		workloadError(w, req, err)
		return
	}
	q := req.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	caller := auth.UserFromContext(req.Context())
	verified, err := h.verifyCaller(req.Context(), caller.ID)
	if err != nil {
		workloadError(w, req, fmt.Errorf("verify scope audit caller: %w", err))
		return
	}
	// Count and page in the same snapshot. A whole registration includes all
	// attributable historical namespaces in it. Exact grants match only one UID.
	opts := &sql.TxOptions{ReadOnly: true}
	if h.db.Driver == "postgres" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := h.db.DB.BeginTx(req.Context(), opts)
	if err != nil {
		workloadError(w, req, fmt.Errorf("begin scoped audit read: %w", err))
		return
	}
	defer func() { _ = tx.Rollback() }()
	actor, err := currentScopeActor(req.Context(), tx, caller.ID, verified)
	if err != nil {
		workloadError(w, req, fmt.Errorf("read scope audit caller: %w", err))
		return
	}
	if !actor.can(id, "audit:scope:read") {
		workloadError(w, req, errScopeDenied)
		return
	}
	const where = " FROM audit_scope_targets s JOIN audit_events e ON e.id=s.event_id WHERE s.registration_uid=? AND (?='' OR s.namespace_uid=?)"
	var total int
	if err := tx.QueryRowContext(req.Context(), "SELECT COUNT(*)"+where, id.RegistrationUID, id.NamespaceUID, id.NamespaceUID).Scan(&total); err != nil {
		workloadError(w, req, fmt.Errorf("count scope audit events: %w", err))
		return
	}
	rows, err := tx.QueryContext(req.Context(), "SELECT e.id,e.ts,e.method,s.operation,s.subject,e.status"+where+" AND (CAST(? AS BIGINT)=0 OR e.id<?) ORDER BY e.id DESC LIMIT ?", id.RegistrationUID, id.NamespaceUID, id.NamespaceUID, before, before, limit)
	if err != nil {
		workloadError(w, req, fmt.Errorf("read scope audit events: %w", err))
		return
	}
	defer func() { _ = rows.Close() }()
	items := []scopedAuditEvent{}
	for rows.Next() {
		var e scopedAuditEvent
		if err := rows.Scan(&e.ID, &e.TS, &e.Method, &e.Operation, &e.Subject, &e.Status); err != nil {
			workloadError(w, req, fmt.Errorf("scan scope audit event: %w", err))
			return
		}
		items = append(items, e)
	}
	if err := rows.Err(); err != nil {
		workloadError(w, req, fmt.Errorf("iterate scope audit events: %w", err))
		return
	}
	writeJSON(w, struct {
		Items []scopedAuditEvent `json:"items"`
		Total int                `json:"total"`
	}{items, total})
}
