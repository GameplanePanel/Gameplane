package audit

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPolicyCommitDeliversOneStoredEvent(t *testing.T) {
	a, logs, webhook, s3 := newSinkAuditor(t)
	const path = "/access/roles/maintenance"
	const reason = `{"operationId":"review-17","before":"old","after":"new"}`
	handler := Middleware(a)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tx, err := a.db.DB.BeginTx(r.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		if err := a.CommitChange(r.Context(), tx, Event{Actor: "operator", Method: r.Method, Path: r.URL.Path, Reason: reason, Status: 204}); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(204)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), "PUT", path, nil))
	var count int
	var stamp string
	if err := a.db.DB.QueryRowContext(t.Context(), "SELECT COUNT(*), MIN(ts) FROM audit_events WHERE path=?", path).Scan(&count, &stamp); err != nil || count != 1 {
		t.Fatalf("committed rows=%d err=%v", count, err)
	}
	if strings.Count(logs.String(), "msg=audit") != 1 {
		t.Fatalf("stdout fan-out: %s", logs.String())
	}
	for name, ch := range map[string]<-chan Event{"webhook": webhook.ch, "S3": s3.ch} {
		if len(ch) != 1 {
			t.Fatalf("%s received %d policy events", name, len(ch))
		}
		e := <-ch
		if e.TS != stamp || e.Actor != "operator" || e.Status != 204 || e.Path != path || e.Reason != reason {
			t.Fatalf("%s received a different event: %+v", name, e)
		}
	}
}

func TestFailedPolicyCommitDoesNotAnnounceSuccess(t *testing.T) {
	a, logs, hook, s3 := newSinkAuditor(t)
	ctx := t.Context()
	conn, err := a.db.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if a.db.Driver == "sqlite" {
		if _, err := conn.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
			t.Fatal(err)
		}
	}
	for _, statement := range []string{
		"CREATE TABLE parents (id INTEGER PRIMARY KEY)",
		"CREATE TABLE changes (id INTEGER REFERENCES parents(id) DEFERRABLE INITIALLY DEFERRED)",
	} {
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "INSERT INTO changes(id) VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	if err := a.CommitChange(ctx, tx, Event{Actor: "operator", Method: "PUT", Path: "/access/roles/example", Status: 204}); err == nil || !strings.Contains(err.Error(), "commit audit event") {
		t.Fatalf("expected deferred foreign key failure at commit: %v", err)
	}
	if logs.Len() != 0 || len(hook.ch) != 0 || len(s3.ch) != 0 {
		t.Fatal("a sink saw an uncommitted policy change")
	}
	var n int
	if err := conn.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM audit_events) + (SELECT COUNT(*) FROM changes)").Scan(&n); err != nil || n != 0 {
		t.Fatalf("failed commit left %d policy/audit records: %v", n, err)
	}
}
