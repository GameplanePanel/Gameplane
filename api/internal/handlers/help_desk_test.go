package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

func TestHelpDeskResetRequiresProfileLocalCredentialAndFreshAuthority(t *testing.T) {
	caller := &auth.User{}
	srv, store, _ := newUsersServer(t, caller)
	seedRole(t, store, "help-desk", "users:profile:read", "users:resetPassword")
	caller.ID = seedUser(t, store, "help-desk-agent", "help-desk", "")
	bindAccountActor(t, store, caller, "help-desk")
	local := seedUser(t, store, "local-player", assignedServersOnly, "original-password")
	pending := seedUser(t, store, "invitee", assignedServersOnly, "")
	superior := seedUser(t, store, "server-operator", "operator", "original-password")
	pgBind(t, store, superior, "operator")
	protected := seedUser(t, store, "protected", "admin", "original-password")
	pgBind(t, store, protected, "admin")
	reset := func(id int64) int {
		code, _ := doReq(t, http.MethodPost, srv.URL+"/users/"+strconv.FormatInt(id, 10)+"/reset-password", map[string]string{"password": "replacement-password"})
		return code
	}
	if got := reset(local); got != 204 {
		t.Fatalf("local reset = %d", got)
	}
	target := srv.URL + "/users/" + strconv.FormatInt(local, 10)
	if code, _ := doReq(t, http.MethodPatch, target, map[string]string{"role": "admin"}); code != http.StatusForbidden {
		t.Fatalf("credential-only role change = %d", code)
	}
	if code, _ := doReq(t, http.MethodDelete, target, nil); code != http.StatusForbidden {
		t.Fatalf("credential-only account deletion = %d", code)
	}
	var currentRole string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT role FROM users WHERE id=?", local).Scan(&currentRole); err != nil || currentRole != assignedServersOnly {
		t.Fatalf("account after denied changes: role=%q err=%v", currentRole, err)
	}
	for _, id := range []int64{pending, protected, superior} {
		if got := reset(id); got != 403 {
			t.Fatalf("protected or nonlocal reset = %d", got)
		}
	}
	if _, err := store.DB.ExecContext(t.Context(), "DELETE FROM role_permissions WHERE role_name='help-desk' AND permission='users:profile:read'"); err != nil {
		t.Fatal(err)
	}
	if got := reset(local); got != 403 {
		t.Fatalf("stale principal without view = %d", got)
	}
}

func TestTokenAdministrationRequiresIndependentReadAndRevoke(t *testing.T) {
	env := newMCPTokenEnv(t)
	seedRole(t, env.store, "token-reviewer", "userTokens:read")
	pgBind(t, env.store, env.alice, "token-reviewer")
	token := mcpTokenCreate(t, mcpTokenRouter(env, env.bob, false), "player-token", 30)
	admin := mcpTokenRouter(env, env.alice, false)
	base := "/users/" + strconv.FormatInt(env.bob, 10) + "/mcp-tokens"
	if w := mcpTokenDo(t, admin, http.MethodGet, base, nil); w.Code != 200 {
		t.Fatalf("list = %d", w.Code)
	}
	revoke := func() int {
		return mcpTokenDo(t, admin, http.MethodDelete, base+"/"+strconv.FormatInt(token.ID, 10), nil).Code
	}
	if got := revoke(); got != 403 {
		t.Fatalf("read-only revoke = %d", got)
	}
	if _, err := env.store.DB.ExecContext(t.Context(), "INSERT INTO role_permissions(role_name,permission) VALUES ('token-reviewer','userTokens:revoke')"); err != nil {
		t.Fatal(err)
	}
	pgBind(t, env.store, env.bob, "admin")
	list := mcpTokenDo(t, admin, http.MethodGet, base, nil)
	var view map[string]any
	if err := json.Unmarshal(list.Body.Bytes(), &view); err != nil || list.Code != 200 || view["editable"] != false {
		t.Fatalf("protected token view=%s, code=%d", list.Body, list.Code)
	}
	if got := revoke(); got != 403 {
		t.Fatalf("protected revoke = %d", got)
	}
	pgBind(t, env.store, env.bob, assignedServersOnly)
	if got := revoke(); got != 204 {
		t.Fatalf("delegated revoke = %d", got)
	}
}
