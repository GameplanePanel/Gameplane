package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestAccessPolicyReadErrorsRetainOperationAndCause(t *testing.T) {
	store := newTestStore(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	check := func(err, cause error, operation string) {
		t.Helper()
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), operation) {
			t.Errorf("expected %q with wrapped cause %v, got %v", operation, cause, err)
		}
	}
	_, err := readTargetSelections(ctx, store.DB, "viewer")
	check(err, context.Canceled, "target selections")
	_, err = readPrimaryAssignment(ctx, store.DB, 1)
	check(err, context.Canceled, "primary assignment")
	_, err = userExists(ctx, store.DB, 1)
	check(err, context.Canceled, "account existence")
	_, err = readScopeBindings(ctx, store.DB, scope.WorkloadIdentity{}, 1)
	check(err, context.Canceled, "workload bindings")
	tx, err := store.BeginUserManagement(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	check(deleteUnusedLocalRole(t.Context(), tx, "expired"), sql.ErrTxDone, "local server role")
	_, err = readPrimaryAssignment(t.Context(), store.DB, 9999)
	check(err, sql.ErrNoRows, "primary assignment")
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/roles", nil)
	_, _, err = roleBuiltin(req, tx, "viewer")
	check(err, sql.ErrTxDone, "panel role kind")
	check(insertPermissions(req, tx, "viewer", []string{"servers:read"}), sql.ErrTxDone, "insert panel permission")
	_, err = panelRoleAssignments(t.Context(), tx, "viewer")
	check(err, sql.ErrTxDone, "panel role assignees")
	_, err = (&roleHandler{db: store}).loadRoles(req.WithContext(ctx))
	check(err, context.Canceled, "panel role snapshot")
}

func TestPolicyAuditFailureRollsBackScopeChange(t *testing.T) {
	store := newTestStore(t)
	router, _ := bindingTestRouter(t, store, bindingTestAdmin(t, store), bindingTestRegistry())
	router = audit.Middleware(audit.New(store))(router)
	query := "?cluster=remote&namespace=" + scope.DefaultNamespace
	body := map[string]any{"name": "audit-held", "operation": "create", "permissions": []string{"servers:inventory"}}
	rr := rawBindingRequest(t, router, "POST", "/scope-roles/preview"+query, body)
	var preview struct{ Preview string }
	if rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &preview) != nil || preview.Preview == "" {
		t.Fatalf("preview: %d %s", rr.Code, rr.Body)
	}
	body["preview"] = preview.Preview
	if _, err := store.DB.ExecContext(t.Context(), `CREATE TRIGGER reject_policy_audit BEFORE INSERT ON audit_events
		WHEN NEW.path='/scope-roles' AND NEW.status=201 BEGIN SELECT RAISE(ABORT, 'audit unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if r := rawBindingRequest(t, router, "POST", "/scope-roles"+query, body); r.Code < 500 {
		t.Fatalf("failed audit returned %d", r.Code)
	}
	var held, success, failed int
	if err := store.DB.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM roles WHERE name='audit-held'),
		(SELECT COUNT(*) FROM audit_events WHERE path='/scope-roles' AND status=201),
		(SELECT COUNT(*) FROM audit_events WHERE path='/scope-roles' AND status>=500)`).Scan(&held, &success, &failed); err != nil || held != 0 || success != 0 || failed != 1 {
		t.Fatalf("role=%d success=%d failed=%d err=%v", held, success, failed, err)
	}
}

func TestPrimaryRoleAuditRecordsProvenanceWithoutCredentials(t *testing.T) {
	store := newTestStore(t)
	actor := bindingTestAdmin(t, store)
	hash, err := auth.HashPassword(t.Context(), "persistent-fixture-admin-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(t.Context(), "UPDATE users SET pw_hash=? WHERE id=?", hash, actor); err != nil {
		t.Fatal(err)
	}
	router, _ := bindingTestRouter(t, store, actor, bindingTestRegistry())
	router = audit.Middleware(audit.New(store))(router)
	send := func(method, path string, body any, status int) []byte {
		t.Helper()
		rr := rawBindingRequest(t, router, method, path, body)
		if rr.Code != status {
			t.Fatalf("%s %s got %d: %s", method, path, rr.Code, rr.Body)
		}
		return rr.Body.Bytes()
	}
	send("POST", "/roles", map[string]any{"name": "server-only", "permissions": []string{"servers:read"}}, 201)
	const secret = "test-account-long-password"
	raw := send("POST", "/users", map[string]string{"username": "subject", "password": secret, "email": "subject@example.test", "role": "server-only"}, 200)
	var user struct{ ID int64 }
	if json.Unmarshal(raw, &user) != nil || user.ID == 0 {
		t.Fatal("missing subject ID")
	}
	path := "/users/" + strconv.FormatInt(user.ID, 10)
	send("PATCH", path, map[string]string{"role": "admin"}, 200)
	send("PATCH", path, map[string]string{"role": "server-only"}, 200)
	send("PATCH", "/roles/server-only", map[string]any{"permissions": []string{"templates:read"}}, 200)
	rows, err := store.DB.QueryContext(t.Context(), `SELECT reason FROM audit_events WHERE path=? AND method='PATCH' AND status=200 ORDER BY id`, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var changes int
	var previous string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var detail struct {
			OperationID   string `json:"operationId"`
			ActorID       int64  `json:"actorId"`
			SubjectID     int64  `json:"subjectId"`
			Before, After primaryAssignment
		}
		if json.Unmarshal([]byte(raw), &detail) != nil || detail.ActorID != actor || detail.SubjectID != user.ID || detail.OperationID == previous || detail.OperationID == "" ||
			detail.Before.Source != "manual" || detail.After.Source != "manual" || detail.Before.Role == detail.After.Role || (detail.After.Role == "admin") != (changes == 0) {
			t.Fatalf("wrong primary change: %s", raw)
		}
		_, virtualAdmin := detail.After.Permissions["*"]["*"]["*"]
		if virtualAdmin != (changes == 0) {
			t.Fatalf("primary wildcard after change %d = %v", changes, virtualAdmin)
		}
		changes++
		previous = detail.OperationID
	}
	if err := rows.Err(); err != nil || changes != 2 {
		t.Fatalf("primary changes=%d err=%v", changes, err)
	}
	var details string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT reason FROM audit_events WHERE path='/roles/server-only' AND method='PATCH'").Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "servers:read") || !strings.Contains(details, "templates:read") || !strings.Contains(details, `"kind":"primary"`) {
		t.Fatalf("missing live role delta or scope: %s", details)
	}
	var leaks int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM audit_events WHERE reason LIKE ? OR reason LIKE ?", "%"+secret+"%", "%subject@example.test%").Scan(&leaks); err != nil || leaks != 0 {
		t.Fatalf("audit credential or profile content in %d events, err=%v", leaks, err)
	}
}
