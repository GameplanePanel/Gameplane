package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestReturningReviewRequiresCurrentAdminAndFreshInventory(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	admin := &auth.User{Username: "review-admin"}
	admin.ID = seedUser(t, store, admin.Username, "admin", "")
	bindAccountActor(t, store, admin, "admin")
	const session = "returning-review-test"
	cookie := reset.BrowserSession(session)
	hash := sha256.Sum256([]byte(session))
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO sessions(token,user_id,csrf_token,expires_at) VALUES (?,?,'csrf',?)",
		hex.EncodeToString(hash[:]), admin.ID, time.Now().Add(time.Hour).UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE access_reset_state SET active=0 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	old := []reset.Scope{{Cluster: "away", Registration: "original", Namespace: "*", Unknown: true}}
	report, err := reset.Inspect(ctx, store, cookie, old)
	if err != nil || len(report.Items) != 1 {
		t.Fatalf("initial review: %+v %v", report, err)
	}
	fence := reset.Fence{Window: "test", Digest: report.Digest, OldReadersDrained: true, WritersIsolated: true, BackupSHA256: strings.Repeat("a", 64), AuditID: report.AuditID, AuditHash: report.AuditHash}
	if _, err := reset.Activate(ctx, store, cookie, old, fence, fence.BackupSHA256); err != nil {
		t.Fatal(err)
	}

	h := serverRolesHandler{store, audit.New(store)}
	live := reset.Scope{Cluster: "away", Registration: "original", Namespace: "games", NamespaceUID: "found",
		Servers: []reset.Server{{Name: "survival", UID: "server-1", Collaborators: []string{"missing"}}}}
	var observations int
	demote := false
	observe := func(ctx context.Context, cluster string) ([]reset.Scope, error) {
		observations++
		if cluster != "away" {
			t.Fatalf("unexpected registration lookup %s", cluster)
		}
		if demote {
			_, err := store.DB.ExecContext(ctx, "DELETE FROM user_role_bindings WHERE binding_kind='primary' AND user_id=?", admin.ID)
			if err != nil {
				return nil, err
			}
		}
		return []reset.Scope{live}, nil
	}
	r := chi.NewRouter()
	r.Post("/access/review/{id}/returning/preview", h.returningInventory(observe, true))
	r.Put("/access/review/{id}/returning", h.returningInventory(observe, false))
	call := func(actor *auth.User, preview bool, token string) *httptest.ResponseRecorder {
		t.Helper()
		method, path := http.MethodPut, "/access/review/"+report.Items[0].ID+"/returning"
		if preview {
			method, path = http.MethodPost, path+"/preview"
		}
		body, err := json.Marshal(map[string]string{"preview": token})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, actor), method, path, bytes.NewReader(body))
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	if w := call(&auth.User{}, true, ""); w.Code != 403 || observations != 0 {
		t.Fatalf("unprivileged request inspected workload: %d, observations %d", w.Code, observations)
	}
	inspect := func() string {
		t.Helper()
		w := call(admin, true, "")
		var preview struct {
			Preview string
			Review  reset.ReturningReview
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.Review.Items) != 1 || preview.Preview == "" {
			t.Fatalf("inspection failed %d %s", w.Code, w.Body)
		}
		return preview.Preview
	}
	token := inspect()
	live.Servers[0].UID = "server-2"
	if w := call(admin, false, token); w.Code != 409 {
		t.Fatalf("stale inventory accepted: %d %s", w.Code, w.Body)
	}
	token = inspect()
	demote = true
	if w := call(admin, false, token); w.Code != 403 {
		t.Fatalf("demoted actor wrote review: %d %s", w.Code, w.Body)
	}
	demote = false
	bindAccountActor(t, store, admin, "admin")
	if w := call(admin, false, token); w.Code != 204 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	var n int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM access_reset_review WHERE source='returning-observation' AND disposition='pending'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("returning records %d err=%v", n, err)
	}
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM server_access_memberships").Scan(&n); err != nil || n != 0 {
		t.Fatalf("unexpected new access: %d err=%v", n, err)
	}
}

func TestPendingReviewItemsRequireIntactEvidence(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	const subject int64 = 1<<35 + 17
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO access_reset_review(id,source,subject_id,cluster,namespace,evidence)
		VALUES('pending-large','supplemental',?,'local','*','{}'),('pending-bad','collaborator',1,'local','games','invalid')`, subject); err != nil {
		t.Fatal(err)
	}
	if rows, err := reviewItems(ctx, store.DB, subject); err != nil || len(rows) != 1 || rows[0].Disposition != "pending" {
		t.Fatalf("large subject ID review items %+v, err=%v", rows, err)
	}
	if rows, err := reviewItems(ctx, store.DB, 0); err == nil || rows != nil || !strings.Contains(err.Error(), "decode access review evidence") {
		t.Fatalf("corrupt evidence returned partial results %+v, err=%v", rows, err)
	}
}
