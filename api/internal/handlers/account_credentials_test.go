package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

type accountCredentialCall func(actor int64, method, path, body string, revoked bool, want int) *httptest.ResponseRecorder

// Exercise the mounted permission table with real browser cookies. Simulate logout
// only after both authentication and route admission, before handler dispatch.
func accountCredentialRoutes(t *testing.T) (*db.Store, *auth.SessionStore, accountCredentialCall) {
	t.Helper()
	ctx := t.Context()
	store, reg := newTestStore(t), bindingTestRegistry()
	sessions := auth.NewSessionStore(store)
	sessions.SetWorkloadPolicy(reg, rbac.WorkloadPermissionAllowed)
	r := chi.NewRouter()
	r.Use(sessions.Authenticate, sessions.MCPTokenGuard, rbac.MiddlewareWithServerAccess(&access.Runtime{Store: store, Registry: reg}, nil))
	var logout, entered bool
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			entered = true
			if logout {
				u := auth.UserFromContext(req.Context())
				res, err := store.DB.ExecContext(req.Context(), "DELETE FROM sessions WHERE user_id=?", u.ID)
				if err != nil {
					t.Fatal(err)
				}
				if n, err := res.RowsAffected(); err != nil || n == 0 {
					t.Fatalf("logout affected %d sessions: %v", n, err)
				}
			}
			next.ServeHTTP(w, req)
		})
	})
	MountUsers(r, store, sessions, reg)
	return store, sessions, func(actor int64, method, path, body string, revoked bool, want int) *httptest.ResponseRecorder {
		t.Helper()
		token, csrf, err := sessions.Create(ctx, actor)
		if err != nil {
			t.Fatal(err)
		}
		logout, entered = revoked, false
		req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: token})
		req.Header.Set("X-Gameplane-CSRF", csrf)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		if !entered || rr.Code != want {
			t.Fatalf("%s %s after logout=%v entered=%v: status %d, want %d", method, path, revoked, entered, rr.Code, want)
		}
		return rr
	}
}

func TestPersonalCredentialsRequireOneExplicitChangeAndLiveSession(t *testing.T) {
	store, sessions, call := accountCredentialRoutes(t)
	ctx := t.Context()
	user := seedUser(t, store, "player", assignedServersOnly, "player-password")
	pgBind(t, store, user, assignedServersOnly)
	const tokens = "/users/me/mcp-tokens"
	const sftp = "/users/me/sftp"
	const login = sftp + "/login-name"
	const keys = sftp + "/keys"
	const password = sftp + "/password"
	const issue = `{"name":"laptop","expiresInDays":30}`
	line := sftpTestEd25519Line(t)
	keyBody := fmt.Sprintf(`{"name":"desk","publicKey":%q}`, line)
	call(user, "PUT", login, `{"loginName":"player-custom"}`, false, 200)
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", login, `{"loginName":"other","LoginName":""}`},
		{"PUT", login, `{}`},
		{"PUT", login, `{"loginName":null}`},
		{"PUT", login, `null`},
		{"POST", keys, keyBody + ` {}`},
		{"POST", tokens, `{"name":"ignored","Name":"laptop","expiresInDays":30}`},
		{"POST", tokens, issue + strings.Repeat(" ", 1<<20)},
		{"POST", password, `{"length":20,"length":40}`},
		{"POST", password, `{"length":20,"extra":false}`},
	} {
		call(user, tc.method, tc.path, tc.body, false, 400)
	}
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", login, `{"loginName":""}`},
		{"POST", keys, keyBody},
		{"POST", password, `{"length":20}`},
		{"POST", tokens, issue},
	} {
		call(user, tc.method, tc.path, tc.body, true, 401)
	}
	if n, custom, err := sessions.SFTPLoginName(ctx, user); err != nil || !custom || n != "player-custom" {
		t.Fatalf("login name changed to %q: %v", n, err)
	}
	if _, found, err := sessions.GetSFTPPasswordHash(ctx, user); err != nil || found {
		t.Fatalf("password created: %v, %v", found, err)
	}
	if list, err := sessions.ListSFTPKeys(ctx, user); err != nil || len(list) != 0 {
		t.Fatalf("keys created: %d, %v", len(list), err)
	}
	if list, err := sessions.ListMCPTokens(ctx, user); err != nil || len(list) != 0 {
		t.Fatalf("tokens created: %d, %v", len(list), err)
	}
	var key auth.SFTPKey
	if err := json.Unmarshal(call(user, "POST", keys, keyBody, false, 201).Body.Bytes(), &key); err != nil || key.ID <= 0 {
		t.Fatalf("create key: %v", err)
	}
	pwd := call(user, "POST", password, `{"length":20}`, false, 200)
	tok := call(user, "POST", tokens, issue, false, 201)
	if pwd.Header().Get("Cache-Control") != "no-store" || tok.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("credential response was cacheable")
	}
	var token createMCPTokenResp
	if err := json.Unmarshal(tok.Body.Bytes(), &token); err != nil || token.ID <= 0 || token.Token == "" {
		t.Fatalf("create token: %v", err)
	}
	for _, path := range []string{sftp, tokens} {
		call(user, "GET", path, "", true, 403)
		if rr := call(user, "GET", path, "", false, 200); strings.Contains(rr.Body.String(), token.Token) {
			t.Fatal("metadata returned a token value")
		}
	}
	for _, path := range []string{keys + "/" + idPath(key.ID), password, tokens + "/" + idPath(token.ID)} {
		call(user, "DELETE", path, "", true, 401)
		call(user, "DELETE", path, "", false, 204)
		call(user, "DELETE", path, "", false, 404)
	}
	call(user, "PUT", login, `{"loginName":""}`, false, 200)
}

func TestAccountPatchRejectsAmbiguousChangesBeforeMutation(t *testing.T) {
	store, _, call := accountCredentialRoutes(t)
	ctx := t.Context()
	admin := bindingTestAdmin(t, store)
	target := seedUser(t, store, "linked", assignedServersOnly, "")
	pgBind(t, store, target, assignedServersOnly)
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO oidc_links(user_id, issuer, subject, email)
		VALUES (?, 'https://idp.example', 'linked-id', 'linked@example.com')`, target); err != nil {
		t.Fatal(err)
	}
	path := "/users/" + idPath(target)
	const change = `{"displayName":"Changed","email":"next@example.com","roleSource":"sso"}`
	atLimit := change + strings.Repeat(" ", (1<<20)-len(change))
	for _, body := range []string{
		`{"role":"viewer","role":"admin"}`,
		`{"role":"viewer","Role":"admin"}`,
		`{"roleSource":"manual","roleSource":"sso"}`,
		`{"role":"viewer","roleSource":"sso"}`,
		`{"email":"first@example.com","Email":"second@example.com"}`,
		`{"email":"Player <player@example.com>"}`,
		`{"email":"one@example.com,two@example.com"}`,
		`{"email":"player@example.com\r\n"}`,
		`{"displayName":"Changed","username":"replacement"}`,
		`null`, change + " {}", atLimit + " ",
	} {
		call(admin, http.MethodPatch, path, body, false, http.StatusBadRequest)
	}
	call(admin, http.MethodPatch, path, change, true, http.StatusForbidden)
	targetView := func(wantDisplay, wantEmail, wantRole, wantSource string) {
		t.Helper()
		got, err := (&userHandler{db: store}).fetchByID(ctx, target)
		if err != nil || got.DisplayName != wantDisplay || got.Email != wantEmail || got.Role != wantRole || got.RoleSource != wantSource {
			t.Fatalf("unexpected account state %+v: %v", got, err)
		}
	}
	targetView("linked", "linked@example.com", assignedServersOnly, db.RoleSourceManual)
	call(admin, http.MethodPatch, path, atLimit, false, http.StatusOK)
	targetView("Changed", "next@example.com", assignedServersOnly, db.RoleSourceSSOPending)
	call(admin, http.MethodPatch, path, `{"role":"viewer"}`, false, http.StatusOK)
	targetView("Changed", "next@example.com", "viewer", db.RoleSourceManual)
}

func TestAccountCredentialChangesRejectStaleRequesterAndPendingSetup(t *testing.T) {
	store, sessions, call := accountCredentialRoutes(t)
	ctx := t.Context()
	admin := bindingTestAdmin(t, store)
	target := seedUser(t, store, "recipient", assignedServersOnly, "existing-password")
	pgBind(t, store, target, assignedServersOnly)
	base := "/users/" + idPath(target)
	token, _, err := sessions.CreateMCPToken(ctx, target, "personal", 30)
	if err != nil {
		t.Fatal(err)
	}
	key, err := sessions.AddSFTPKey(ctx, target, "desktop", sftpTestEd25519Line(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.GenerateAndStoreSFTPPassword(ctx, target, 20); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{base + "/mcp-tokens", base + "/sftp"} {
		call(admin, "GET", path, "", true, 403)
		call(admin, "GET", path, "", false, 200)
	}
	for _, path := range []string{base + "/mcp-tokens/" + idPath(token.ID), base + "/sftp/keys/" + idPath(key.ID), base + "/sftp/password"} {
		call(admin, "DELETE", path, "", true, 403)
		call(admin, "DELETE", path, "", false, 204)
	}
	const change = `{"password":"replacement-password"}`
	reset := base + "/reset-password"
	if _, _, err := sessions.Create(ctx, target); err != nil {
		t.Fatal(err)
	}
	call(admin, "POST", reset, change, true, 403)
	call(admin, "POST", reset, `{"password":"original-password","Password":"replacement-password"}`, false, 400)
	call(admin, "POST", reset, change+` {}`, false, 400)
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO member_account_invitations(user_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES(?,'','','','',0)`, target); err != nil {
		t.Fatal(err)
	}
	call(admin, "POST", reset, change, false, 403)
	if !strings.Contains(call(admin, "GET", base+"/profile", "", false, 200).Body.String(), `"localCredential":false`) {
		t.Fatal("pending account exposed a password reset")
	}
	if u, err := (&userHandler{db: store}).fetchByID(ctx, target); err != nil || u.Provider != "pending" {
		t.Fatalf("provider=%q, err=%v", u.Provider, err)
	}
	check := func(password string, wantEpoch, wantSessions int) {
		t.Helper()
		var hash string
		var epoch, active int
		if err := store.DB.QueryRowContext(ctx, `SELECT pw_hash,session_epoch,(SELECT COUNT(*) FROM sessions WHERE user_id=u.id) FROM users u WHERE id=?`, target).Scan(&hash, &epoch, &active); err != nil {
			t.Fatal(err)
		}
		if valid, err := auth.VerifyPassword(ctx, password, hash); err != nil || !valid || epoch != wantEpoch || active != wantSessions {
			t.Fatalf("password valid=%v epoch=%d active=%d: %v", valid, epoch, active, err)
		}
	}
	check("existing-password", 0, 1)
	if _, err := store.DB.ExecContext(ctx, "DELETE FROM member_account_invitations WHERE user_id=?", target); err != nil {
		t.Fatal(err)
	}
	call(admin, "POST", reset, change, false, 204)
	check("replacement-password", 1, 0)
}
