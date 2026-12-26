package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db/dbtest"
)

func TestBootstrapRecoversAfterFinalSSOAdminDemotion(t *testing.T) {
	ctx := t.Context()
	dsn := dsnIn(t)
	store := mustOpen(t, dsn)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	// The committed state left by a verified IdP demotion. The real
	// callback-to-database transition is exercised by auth's OIDC suites.
	var alexID int64
	if err := store.DB.QueryRowContext(ctx, `INSERT INTO users(username,display_name,email,role,role_source)
		VALUES ('alex','Alex','alex@example.test','viewer','sso') RETURNING id`).Scan(&alexID); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, alexID, "local", "viewer"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO config(key,value) VALUES ('auth','{"providers":[{"name":"local","kind":"local","enabled":false}]}')`); err != nil {
		t.Fatal(err)
	}
	if n, err := store.UsablePrimaryAdminCount(ctx, store.DB); err != nil || n != 0 {
		t.Fatalf("before recovery=%d, %v", n, err)
	}
	if _, err := runBootstrap(t, dsn, "operator-recovery-passphrase\n", "--username=recovery", "--password-stdin", "--enable-local-login"); err != nil {
		t.Fatal(err)
	}
	if n, err := store.UsablePrimaryAdminCount(ctx, store.DB); err != nil || n != 1 {
		t.Fatalf("after recovery=%d, %v", n, err)
	}
	sessions := auth.NewSessionStore(store)
	reg := auth.NewRegistry(store, nil, nil, "", nil)
	login := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, "POST", "/auth/login", strings.NewReader(`{"username":"recovery","password":"operator-recovery-passphrase"}`))
	req.Header.Set("Content-Type", "application/json")
	auth.NewLocal(store).HandleLogin(sessions, reg).ServeHTTP(login, req)
	if login.Code != http.StatusOK {
		t.Fatalf("recovery login=%d: %s", login.Code, login.Body)
	}
	req = httptest.NewRequestWithContext(ctx, "GET", "/admin/config/auth", nil)
	resp := login.Result()
	defer func() { _ = resp.Body.Close() }()
	for _, c := range resp.Cookies() {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	sessions.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !auth.UserFromContext(r.Context()).IsPrimaryAdmin() {
			t.Fatal("recovered account lacks reserved panel authority")
		}
		w.WriteHeader(204)
	})).ServeHTTP(rr, req)
	if rr.Code != 204 {
		t.Fatalf("recovery cookie refused: %d", rr.Code)
	}
	perms, err := sessions.LoadPerms(ctx, alexID)
	if err != nil {
		t.Fatal(err)
	}
	alex := &auth.User{Perms: perms}
	if alex.IsPrimaryAdmin() || !alex.Can("servers:read", true, "local", "games") {
		t.Fatal("operator recovery changed Alex's current rights")
	}
}

func TestBootstrapForceCannotClaimPendingInvitation(t *testing.T) {
	ctx := t.Context()
	dsn := dsnIn(t)
	store := mustOpen(t, dsn)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const disabled = `{"providers":[{"kind":"local","enabled":false}]}`
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO config(key,value) VALUES ('auth',?)", disabled); err != nil {
		t.Fatal(err)
	}
	var issuer, pending int64
	if err := store.DB.QueryRowContext(ctx, "INSERT INTO users(username, role) VALUES ('issuer','admin') RETURNING id").Scan(&issuer); err != nil {
		t.Fatal(err)
	}
	if err := store.DB.QueryRowContext(ctx, "INSERT INTO users(username, role) VALUES ('pending','viewer') RETURNING id").Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,token_hash)
		VALUES (?,?,'r','n','s','',0,'original')`, pending, issuer); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, pending, "local", "viewer"); err != nil {
		t.Fatal(err)
	}
	tryRecovery := func(name string) error {
		t.Helper()
		log, err := runBootstrapContext(ctx, t, dsn, "recovery-passphrase\n", "--username="+name, "--password-stdin", "--enable-local-login", "--force")
		if err == nil || strings.Contains(log, "re-enabled") {
			t.Fatalf("unexpected success for %s: %v, %s", name, err, log)
		}
		if raw, ok, err := store.ConfigValue(ctx, "auth"); err != nil || !ok || raw != disabled {
			t.Fatalf("failed recovery changed the provider for %s: %v", name, err)
		}
		return err
	}
	if err := tryRecovery("pending"); !strings.Contains(err.Error(), "new username") {
		t.Fatalf("missing recovery guidance: %v", err)
	}
	var unchanged int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users u JOIN member_account_invitations i ON u.id=i.user_id
		JOIN user_role_bindings b ON u.id=b.user_id AND u.role=b.role_name AND b.binding_kind='primary'
		WHERE u.username='pending' AND u.pw_hash IS NULL AND u.role='viewer' AND u.session_epoch=0 AND i.token_hash='original'`).Scan(&unchanged); err != nil || unchanged != 1 {
		t.Fatalf("pending grant or link changed: %d, %v", unchanged, err)
	}
	dbtest.RejectWrites(ctx, t, store, "INSERT", "user_role_bindings", "", "binding unavailable")
	if err := tryRecovery("fresh"); !strings.Contains(err.Error(), "binding unavailable") {
		t.Fatalf("recovery did not reach the binding failure: %v", err)
	}
	var created int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE username='fresh'").Scan(&created); err != nil || created != 0 {
		t.Fatalf("failed binding left %d recovery accounts: %v", created, err)
	}
}

func TestBootstrapForceRecoversSuspendedAdmin(t *testing.T) {
	ctx := t.Context()
	dsn := dsnIn(t)
	store := mustOpen(t, dsn)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO users(id, username, role, role_source, suspended)
		VALUES (1, 'recovery', 'admin', 'sso', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, 1, "local", "admin"); err != nil {
		t.Fatal(err)
	}
	out, err := runBootstrap(t, dsn, "operator-recovery-passphrase\n", "--username=recovery", "--password-stdin", "--force")
	if err != nil || !strings.Contains(out, "lifted suspension") {
		t.Fatalf("bootstrap did not report recovered suspension: %s, %v", out, err)
	}
	if n, err := store.UsablePrimaryAdminCount(ctx, store.DB); err != nil || n != 1 {
		t.Fatalf("after recovery=%d, %v", n, err)
	}
	if source, err := store.RoleSource(ctx, 1); err != nil || source != "manual" {
		t.Fatalf("recovered role source=%q, %v", source, err)
	}
}
