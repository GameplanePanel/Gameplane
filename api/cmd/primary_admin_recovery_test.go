package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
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
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO users(id,username,display_name,email,role,role_source)
		VALUES (1,'alex','Alex','alex@example.test','viewer','sso')`); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClusterRoleBinding(ctx, nil, 1, "local", "viewer"); err != nil {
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
	perms, err := sessions.LoadPerms(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	alex := &auth.User{Perms: perms}
	if alex.IsPrimaryAdmin() || !alex.Can("servers:read", true, "local", "games") {
		t.Fatal("operator recovery changed Alex's current rights")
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
