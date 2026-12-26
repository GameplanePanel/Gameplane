package auth

import (
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func pendingCredentialFixture(t *testing.T, store *db.Store, id int64) {
	t.Helper()
	var issuer int64
	if err := store.DB.QueryRowContext(t.Context(), "INSERT INTO users(username,role) VALUES('inviter','admin') RETURNING id").Scan(&issuer); err != nil {
		t.Fatal(err)
	}
	// The link has been cancelled. Any prior or inconsistent credential must
	// remain unusable while the account awaits explicit activation.
	if _, err := store.DB.ExecContext(t.Context(), `INSERT INTO member_account_invitations
		(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,primary_role,targets)
		SELECT id,?,'','','',email,session_epoch,role,'[]' FROM users WHERE id=?`, issuer, id); err != nil {
		t.Fatal(err)
	}
}

func TestPendingSetupDoesNotConveyPrivileges(t *testing.T) {
	ctx := t.Context()
	store := newAuthDB(t)
	if _, err := store.DB.ExecContext(ctx, "INSERT INTO roles(name) VALUES('maintainer')"); err != nil {
		t.Fatal(err)
	}
	seedUser(t, store, "alice", "old-password", "maintainer")
	for _, statement := range []string{
		"INSERT INTO role_permissions(role_name,permission) VALUES('maintainer','servers:security')",
		"INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind,registration_uid) VALUES(1,'viewer','remote','*','workload','reg-2')",
	} {
		if _, err := store.DB.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetClusterRoleBinding(ctx, nil, 1, "local", "maintainer"); err != nil {
		t.Fatal(err)
	}
	target := scope.WorkloadIdentity{Cluster: "local", RegistrationUID: "reg-1", Namespace: "games", NamespaceUID: "ns-1"}
	check := func(live bool) {
		t.Helper()
		perms, err := LoadPrimaryPerms(ctx, store.DB, 1)
		if err != nil || (&User{Perms: perms}).Can("servers:security", true, "local", "games") != live {
			t.Fatalf("primary permission live=%v: %v %v", live, perms, err)
		}
		grants, err := ReadWorkloadGrants(ctx, store.DB, 1)
		if err != nil || (len(grants) != 0) != live {
			t.Fatalf("workload permission live=%v: %v %v", live, grants, err)
		}
		targets, err := SelectedFleetTargets(ctx, store.DB, 1, target, "servers:security")
		if err != nil || targets["runAsUser"] != live {
			t.Fatalf("field selection live=%v: %v %v", live, targets, err)
		}
	}
	check(true)
	pendingCredentialFixture(t, store, 1)
	check(false)
	perms, grants, err := PreviewReactivationGrants(ctx, store.DB, 1)
	if err != nil || !(&User{Perms: perms}).Can("servers:security", true, "local", "games") || len(grants) != 1 {
		t.Fatalf("missing prospective grants: %v %v %v", perms, grants, err)
	}
}

func TestPendingSetupRefusesBrowserMCPAndSFTPCredentials(t *testing.T) {
	ctx := t.Context()
	store := newAuthDB(t)
	seedUser(t, store, "alice", "old-password", "admin")
	s := NewSessionStore(store)
	browser, _, err := s.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, mcp, err := s.CreateMCPToken(ctx, 1, "old-mcp", 7)
	if err != nil {
		t.Fatal(err)
	}
	password, err := s.GenerateAndStoreSFTPPassword(ctx, 1, 24)
	if err != nil {
		t.Fatal(err)
	}
	sftp, _, err := s.IssueSFTPSession(ctx, 1, "local", "password", 0)
	if err != nil {
		t.Fatal(err)
	}
	_, verified, err := s.VerifySFTPLogin(ctx, "alice", password, "")
	if err != nil {
		t.Fatal(err)
	}
	pendingCredentialFixture(t, store, 1)
	if user, _, err := NewLocal(store).fetchUser(ctx, "alice"); err == nil || user != nil {
		t.Fatal("pending setup allowed password login")
	}
	if _, _, err := s.lookup(ctx, browser); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("pending browser lookup: %v", err)
	}
	if _, _, err := s.lookupMCPToken(ctx, mcp); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("pending MCP lookup: %v", err)
	}
	digest := sessionDigest(sftp)
	if _, _, err := s.LookupSFTPSession(ctx, digest); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("pending SFTP lookup: %v", err)
	}
	revoked, err := s.CheckSFTPSessions(ctx, "local", []string{digest})
	if err != nil || !slices.Equal(revoked, []string{digest}) {
		t.Fatalf("pending session was extended: %v %v", revoked, err)
	}
	if token, _, err := s.Create(ctx, 1); token != "" || !errors.Is(err, errSessionInvalid) {
		t.Fatalf("new browser session: %v", err)
	}
	if token, _, err := s.createAtEpoch(ctx, 1, 0); token != "" || !errors.Is(err, errSessionInvalid) {
		t.Fatalf("new browser login: %v", err)
	}
	if _, token, err := s.CreateMCPToken(ctx, 1, "new-mcp", 7); token != "" || !errors.Is(err, ErrCredentialSessionChanged) {
		t.Fatalf("new MCP credential: %v", err)
	}
	if token, _, err := s.IssueSFTPSession(ctx, 1, "local", "password", 0); token != "" || !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("new SFTP session: %v", err)
	}
	if _, _, err := s.VerifySFTPLogin(ctx, "alice", password, ""); !errors.Is(err, errSessionInvalid) {
		t.Fatalf("pending SFTP password login: %v", err)
	}
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := verified.currentCredential(ctx, tx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("earlier password verification survived pending setup: %v", err)
	}
}

func TestSSOMatchingProfileCannotClaimPendingAccount(t *testing.T) {
	ctx := t.Context()
	f := newSignInFixture(t, &ProviderPolicy{Rules: []RoleRule{{Group: "ops", Role: "operator"}}})
	var pending int64
	if err := f.store.DB.QueryRowContext(ctx, `INSERT INTO users(username,display_name,email,role)
		VALUES('alice','Alice',?,'admin') RETURNING id`, f.idp.email).Scan(&pending); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetClusterRoleBinding(ctx, nil, pending, "local", "admin"); err != nil {
		t.Fatal(err)
	}
	pendingCredentialFixture(t, f.store, pending)
	profile := oidcProfile{Sub: f.idp.subject, PreferredUsername: "alice", Email: f.idp.email}
	other, out, err := f.o.applySignIn(ctx, f.idp.issuer(), profile, Decision{Role: "viewer"}, true)
	if err != nil || !out.Applied || other.ID == pending || other.Username == "alice" || other.Role != "viewer" {
		t.Fatalf("independent identity claimed invitation: %+v %+v %v", other, out, err)
	}
	// An inconsistent old link cannot turn the pending account into a
	// sign-in even if it points at a role the provider would admit.
	if _, err := f.store.DB.ExecContext(ctx, `UPDATE oidc_links SET user_id=? WHERE user_id=?`, pending, other.ID); err != nil {
		t.Fatal(err)
	}
	f.mustRefuse("ops")
	f.wantLastEvent("oidc role decision: provider=corp rule=1 group=ops role=operator source=manual result=refused_pending", http.StatusForbidden)
	var unchanged bool
	if err := f.store.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users u WHERE u.id=? AND u.role='admin' AND u.pw_hash IS NULL
		AND NOT EXISTS(SELECT 1 FROM sessions s WHERE s.user_id=u.id))`, pending).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("pending account changed at sign-in: %v", err)
	}
}

func TestSSORefusesMissingSubject(t *testing.T) {
	f := newSignInFixture(t, &ProviderPolicy{})
	f.idp.subject = ""
	if rr := f.login(); rr.Code != http.StatusBadRequest && rr.Code != http.StatusUnauthorized {
		t.Fatalf("missing OIDC subject returned %d", rr.Code)
	}
	if _, _, ok := f.stored(); ok {
		t.Fatal("missing subject created an identity")
	}
}
