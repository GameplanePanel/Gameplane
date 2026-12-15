package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestPolicyWritersRejectRevokedSession(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	admin := bindingTestAdmin(t, store)
	subject := seedUser(t, store, "subject", assignedServersOnly, "recipient-password")
	pgBind(t, store, subject, assignedServersOnly)
	subjectID := strconv.FormatInt(subject, 10)
	const ns = scope.DefaultNamespace
	k, _ := reg.Get(scope.DefaultCluster)
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	server := fleetObject("GameServer", ns, "arena", "arena-uid")
	if _, err := servers.Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	var revoke, revoked bool
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if revoke {
				res, err := store.DB.ExecContext(req.Context(), "DELETE FROM sessions WHERE user_id=?", admin)
				if err != nil {
					t.Fatal(err)
				}
				if n, err := res.RowsAffected(); err != nil || n == 0 {
					t.Fatalf("revoke affected %d sessions: %v", n, err)
				}
				revoked = true
			}
			next.ServeHTTP(w, req)
		})
	})
	auditor := audit.New(store)
	MountServerRoles(r, store, auditor)
	MountRolesWithHelm(r, store, nil, reg)
	MountUsers(r, store, sessions, reg)
	MountServerMembers(r, store, auditor)
	MountMemberOptions(r, store)
	const grants = `"grants":[{"action":"server.view"}]`
	const local = "/servers/arena/access/"
	tests := []struct {
		method, path, body string
		want               int
	}{
		{"GET", "/access/roles", "", 200},
		{"GET", "/roles", "", 200},
		{"GET", "/roles/permissions", "", 200},
		{"GET", "/roles/permissions/options?key=servers:security", "", 200},
		{"POST", "/roles", `{"name":"revoked","permissions":["users:lookup"]}`, 201},
		{"POST", "/scope-roles/preview?cluster=local&namespace=" + ns, `{"operation":"create","name":"scoped","permissions":["servers:inventory"]}`, 200},
		{"POST", local + "roles", `{"name":"temporary",` + grants + `}`, 201},
		{"POST", local + "members/preview", `{"operation":"invite","userId":` + subjectID + `,` + grants + `}`, 200},
		{"GET", local + "members", "", 200},
		{"GET", local + "members/options", "", 200},
		{"POST", "/users/" + subjectID + "/disable", "", 204},
	}
	for _, deny := range []bool{true, false} {
		for _, tc := range tests {
			revoke, revoked = deny, false
			token, csrf, err := sessions.Create(ctx, admin)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequestWithContext(ctx, tc.method, tc.path, strings.NewReader(tc.body))
			req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
			req.Header.Set("X-Gameplane-CSRF", csrf)
			req.Header.Set("X-Gameplane-Server-UID", "arena-uid")
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)
			want := tc.want
			if deny {
				want = http.StatusForbidden
			}
			if rr.Code != want || revoked != deny {
				t.Fatalf("%s %s revoke=%v revoked=%v got %d %s, want %d", tc.method, tc.path, deny, revoked, rr.Code, rr.Body, want)
			}
		}
		if deny {
			var changes int
			if err := store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM roles WHERE name IN ('scoped','revoked')) +
				(SELECT COUNT(*) FROM server_access_roles WHERE name='temporary') + (SELECT suspended FROM users WHERE id=?)`, subject).Scan(&changes); err != nil || changes != 0 {
				t.Fatalf("revoked credential changed %d rows: %v", changes, err)
			}
		}
	}
}

func TestMemberWritesRecheckOwnerAndUIDAfterBody(t *testing.T) {
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	seedRole(t, store, "lookup", "users:lookup")
	owner := seedUser(t, store, "owner", "lookup", "owner-password")
	pgBind(t, store, owner, "lookup")
	subject := seedUser(t, store, "recipient", assignedServersOnly, "recipient-password")
	pgBind(t, store, subject, assignedServersOnly)
	const ns = scope.DefaultNamespace
	k, _ := reg.Get(scope.DefaultCluster)
	servers := k.Dynamic.Resource(kube.GVRs["servers"]).Namespace(ns)
	server := fleetObject("GameServer", ns, "arena", "arena-uid")
	server.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(owner, 10)})
	if _, err := servers.Create(ctx, server, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	MountServerMembers(r, store, audit.New(store))
	token, csrf, err := sessions.Create(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	post := func(path, payload string, before func(), want int) []byte {
		t.Helper()
		body := &ownerRequestReader{reader: strings.NewReader(payload), before: before}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/servers/arena/access/"+path, body)
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		req.Header.Set("X-Gameplane-Server-UID", "arena-uid")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if body.before != nil || rec.Code != want {
			t.Fatalf("%s got %d %s, want %d after body read", path, rec.Code, rec.Body, want)
		}
		return rec.Body.Bytes()
	}
	const invite = `{"operation":"invite","subject":"recipient","grants":[{"action":"server.view"}]}`
	var result struct{ Preview string }
	if err := json.Unmarshal(post("members/preview", invite, nil, 200), &result); err != nil || result.Preview == "" {
		t.Fatalf("preview: %+v %v", result, err)
	}
	edit := strings.TrimSuffix(invite, "}") + `,"preview":"` + result.Preview + `"}`
	replace := func() {
		obj := server.DeepCopy()
		obj.SetUID("replacement")
		if _, err := servers.Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	transfer := func() {
		obj := server.DeepCopy()
		obj.SetAnnotations(map[string]string{ownerIDAnnotation: strconv.FormatInt(subject, 10)})
		if _, err := servers.Update(ctx, obj, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ path, body string }{{"members", edit}, {"roles", `{"name":"crew","grants":[{"action":"server.view"}]}`}} {
		post(tc.path, tc.body, replace, http.StatusConflict)
		if _, err := servers.Update(ctx, server.DeepCopy(), metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		post(tc.path, tc.body, transfer, http.StatusForbidden)
		if _, err := servers.Update(ctx, server.DeepCopy(), metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	var changes int
	if err := store.DB.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM server_access_memberships) +
		(SELECT COUNT(*) FROM server_access_roles WHERE name='crew')`).Scan(&changes); err != nil || changes != 0 {
		t.Fatalf("stale placement changed %d rows: %v", changes, err)
	}
	post("members", edit, nil, http.StatusNoContent)
}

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
