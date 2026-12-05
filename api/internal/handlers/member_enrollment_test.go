package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestPrepareMemberAccountAndAcceptOneTimeInvitation(t *testing.T) {
	ctx := t.Context()
	t.Setenv("GAMEPLANE_INVITE_PUBLIC_URL", "http://127.0.0.1:8080")
	store := newTestStore(t)
	admin := bindingTestAdmin(t, store)
	seedRole(t, store, "member-inviter", "users:lookup", "users:invite")
	lead := seedUser(t, store, "shift-lead", "member-inviter", "")
	pgBind(t, store, lead, "member-inviter")
	ns := scope.DefaultNamespace
	target := access.Target{Cluster: "local", RegistrationUID: "reg", Namespace: ns, NamespaceUID: "ns", Name: "arena", UID: "arena-uid"}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO server_access_memberships(user_id,registration_uid,namespace_uid,server_uid,cluster,namespace,server_name,grants)
		VALUES (?,'reg','ns','arena-uid','local',?,'arena','[{"action":"server.view"},{"action":"members.view"},{"action":"members.invite"}]')`, lead, ns); err != nil {
		t.Fatal(err)
	}
	actor := lead
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			perms, err := auth.LoadPrimaryPerms(req.Context(), store.DB, actor)
			if err != nil {
				t.Fatal(err)
			}
			reqCtx := auth.WithUser(req.Context(), &auth.User{ID: actor, Perms: perms})
			reqCtx = access.WithBinding(reqCtx, access.Binding{Server: access.Server{Target: target, Object: &unstructured.Unstructured{}}})
			next.ServeHTTP(w, req.WithContext(reqCtx))
		})
	})
	MountServerMembers(r, store, audit.New(store))
	public := AcceptMemberInvitation(store, auth.NewRegistry(store, nil, nil, "", nil))
	call := func(handler http.Handler, path, uid string, body any, want int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Gameplane-Server-UID", uid)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("%s: got %d, want %d", path, out.Code, want)
		}
		return out.Body.Bytes()
	}
	count := func(query string, id any, want int) {
		t.Helper()
		var n int
		if err := store.DB.QueryRowContext(ctx, query, id).Scan(&n); err != nil || n != want {
			t.Fatalf("expected %d rows, got %d (%v)", want, n, err)
		}
	}
	const path = "/servers/arena/access/members"
	body := map[string]any{"operation": "invite", "subject": "new-player", "newAccount": map[string]string{}}
	// Use a concrete, transferable grant. A denied proposal must roll back
	// even the new pending account.
	body["grants"] = []map[string]string{{"action": "power.stop"}}
	call(r, path+"/preview", target.UID, body, 403)
	count("SELECT COUNT(*) FROM users WHERE username=?", "new-player", 0)
	body["grants"] = []map[string]string{{"action": "server.view"}}
	call(r, path+"/preview", "replaced", body, 409)
	var review struct {
		Account memberEnrollment
		Preview string
	}
	preview := func() {
		t.Helper()
		review.Account = memberEnrollment{}
		if err := json.Unmarshal(call(r, path+"/preview", target.UID, body, 200), &review); err != nil || review.Preview == "" {
			t.Fatal("missing preview", err)
		}
	}
	preview()
	if review.Account.Status != "pending" || review.Account.SetupURL != "" {
		t.Fatal("invite-only operator received a credential")
	}
	id := review.Account.UserID
	count("SELECT COUNT(*) FROM users WHERE id=? AND role='@assigned-servers-only' AND pw_hash IS NULL", id, 1)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?", id, 0)
	actor = admin
	preview()
	token := strings.TrimPrefix(review.Account.SetupURL, "http://127.0.0.1:8080/login#invite=")
	if len(token) != 43 || review.Account.UserID != id || review.Account.Status != "manual" {
		t.Fatal("new manual link was not bound to the original pending account")
	}
	preview()
	second := strings.TrimPrefix(review.Account.SetupURL, "http://127.0.0.1:8080/login#invite=")
	if second == token || len(second) != 43 {
		t.Fatal("reissued setup link did not rotate")
	}
	const password = "local-player-passphrase"
	accept := func(secret string, want int) {
		t.Helper()
		call(public, "/auth/accept-invitation", "", map[string]string{"token": secret, "password": password}, want)
	}
	accept(token, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET expires_at=0 WHERE user_id=?", id); err != nil {
		t.Fatal(err)
	}
	accept(second, 403)
	commit := map[string]any{"operation": "invite", "userId": id, "grants": body["grants"], "preview": review.Preview}
	call(r, path, target.UID, commit, 204)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?", id, 1)
	var renewed memberEnrollment
	renewPath := path + "/" + strconv.FormatInt(id, 10) + "/invitation"
	call(r, renewPath, "replaced", nil, 409)
	if err := json.Unmarshal(call(r, renewPath, target.UID, nil, 200), &renewed); err != nil {
		t.Fatal(err)
	}
	final := strings.TrimPrefix(renewed.SetupURL, "http://127.0.0.1:8080/login#invite=")
	// Simulate an invitation left behind by an older SQLite account deletion.
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET issuer_id=0 WHERE user_id=?", id); err != nil {
		t.Fatal(err)
	}
	accept(final, 403)
	if _, err := store.DB.ExecContext(ctx, "UPDATE member_account_invitations SET issuer_id=? WHERE user_id=?", lead, id); err != nil {
		t.Fatal(err)
	}
	accept(final, 204)
	accept(final, 403)
	call(r, renewPath, target.UID, nil, 404)
	var hash string
	if err := store.DB.QueryRowContext(ctx, "SELECT pw_hash FROM users WHERE id=?", id).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if ok, err := auth.VerifyPassword(ctx, password, hash); err != nil || !ok {
		t.Fatal("submitted initial password was not installed", err)
	}

	// An email-only inviter can provision a pending account and safely retry
	// delivery. A connection refused by a loopback relay sends no real mail.
	t.Setenv("GAMEPLANE_INVITE_SMTP_HOST", "127.0.0.1")
	t.Setenv("GAMEPLANE_INVITE_SMTP_PORT", "0")
	t.Setenv("GAMEPLANE_INVITE_SMTP_FROM", "panel@example.test")
	t.Setenv("GAMEPLANE_INVITE_SMTP_TLS", "none")
	actor = lead
	body["subject"] = "email-player"
	body["newAccount"] = map[string]string{"email": "player@example.test"}
	preview()
	emailID := review.Account.UserID
	if review.Account.Status != "emailFailed" || review.Account.SetupURL != "" {
		t.Fatal("failed mail exposed a setup link or an incorrect delivery status")
	}
	preview()
	if review.Account.UserID != emailID || review.Account.Status != "emailFailed" || review.Account.SetupURL != "" {
		t.Fatal("email retry changed the recipient or returned the secret")
	}
	body["newAccount"] = map[string]string{"email": "wrong@example.test"}
	call(r, path+"/preview", target.UID, body, 409)
	body["subject"] = "shift-lead"
	call(r, path+"/preview", target.UID, body, 409)
	count("SELECT COUNT(*) FROM users WHERE id=? AND email='player@example.test' AND pw_hash IS NULL", emailID, 1)
	count("SELECT COUNT(*) FROM server_access_memberships WHERE user_id=?", emailID, 0)
}
