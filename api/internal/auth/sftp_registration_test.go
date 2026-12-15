package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

type sftpGenerationFixture struct{ uid string }

func (f *sftpGenerationFixture) ResolveWorkloadScope(_ context.Context, cl, ns string) (scope.WorkloadIdentity, error) {
	return scope.WorkloadIdentity{Cluster: cl, Namespace: ns, RegistrationUID: f.uid}, nil
}

type replacingEndpoint struct{ update func(context.Context) }

func (f replacingEndpoint) ResolveWorkloadScope(ctx context.Context, cl, ns string) (scope.WorkloadIdentity, error) {
	// A previous generation check completes after a new endpoint was saved.
	f.update(ctx)
	return scope.WorkloadIdentity{Cluster: cl, Namespace: ns, RegistrationUID: "first"}, nil
}

func TestDelayedEndpointWriteCannotReplaceNewRegistration(t *testing.T) {
	ctx := t.Context()
	store := newAuthDB(t)
	s := NewSessionStore(store)
	generation := &sftpGenerationFixture{"first"}
	eligible := func(string, bool) bool { return false }
	s.SetWorkloadPolicy(generation, eligible)
	ep := SFTPClusterEndpoint{Cluster: "west", Address: "first.example", HostKeyFingerprint: "fp"}
	if _, err := s.SetSFTPClusterEndpoint(ctx, ep); err != nil {
		t.Fatal(err)
	}
	replacement := NewSessionStore(store)
	replacement.SetWorkloadPolicy(&sftpGenerationFixture{"second"}, eligible)
	s.SetWorkloadPolicy(replacingEndpoint{func(check context.Context) {
		live := ep
		live.Address = "current.example"
		if _, err := replacement.SetSFTPClusterEndpoint(check, live); err != nil {
			t.Fatal(err)
		}
	}}, eligible)
	if _, err := s.SetSFTPClusterEndpoint(ctx, ep); !errors.Is(err, ErrCredentialSessionChanged) {
		t.Fatalf("late write for prior generation: %v", err)
	}
	if got, found, err := replacement.GetSFTPClusterEndpoint(ctx, "west"); err != nil || !found || got.Address != "current.example" {
		t.Fatalf("replacement endpoint lost: %+v %v", got, err)
	}
}

func TestSFTPSameNameRegistrationReplacement(t *testing.T) {
	ctx := t.Context()
	store := newAuthDB(t)
	seedUser(t, store, "alex", "hunter2", "viewer")
	s := NewSessionStore(store)
	user := sftpUserID(t, s, "alex")
	generation := &sftpGenerationFixture{"first"}
	s.SetWorkloadPolicy(generation, func(string, bool) bool { return false })
	tok, raw, err := s.CreateSFTPServiceToken(ctx, "west")
	if err != nil {
		t.Fatal(err)
	}
	issued, _, err := s.IssueSFTPSessionForToken(ctx, user, "west", "password", 0, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.SetSFTPClusterEndpoint(ctx, SFTPClusterEndpoint{Cluster: "west", Address: "west.example", HostKeyFingerprint: "fp"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateSFTPService(ctx, raw); err != nil {
		t.Fatal(err)
	}
	generation.uid = "replacement"
	if _, _, err := s.AuthenticateSFTPService(ctx, raw); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old service credential: %v", err)
	}
	if _, _, err := s.LookupSFTPSessionToken(ctx, issued); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old user session: %v", err)
	}
	if invalid, err := s.CheckSFTPSessions(ctx, "west", []string{sessionDigest(issued)}); err != nil || len(invalid) != 1 {
		t.Fatalf("active connection: %v %v", invalid, err)
	}
	if err := s.EndSFTPSessions(ctx, "west", []string{sessionDigest(issued)}); err != nil {
		t.Fatal(err)
	}
	var active int
	if err := store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sftp_sessions WHERE digest=? AND registration_uid='first' AND revoked_at IS NULL`, sessionDigest(issued)).Scan(&active); err != nil || active != 1 {
		t.Fatalf("replacement changed retired registration sessions: %d %v", active, err)
	}
	if _, _, err := s.IssueSFTPSessionForToken(ctx, user, "west", "password", 0, tok.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("mint through stale credential: %v", err)
	}
	if _, found, err := s.GetSFTPClusterEndpoint(ctx, "west"); err != nil || found {
		t.Fatalf("old endpoint visible: %v %v", found, err)
	}
	if rows, err := s.ListSFTPServiceTokens(ctx, "west"); err != nil || len(rows) != 0 {
		t.Fatalf("old token visible: %v %v", rows, err)
	}
	if err := s.RevokeSFTPServiceToken(ctx, "west", tok.ID); !errors.Is(err, ErrSFTPNotFound) {
		t.Fatalf("old token reached from replacement: %v", err)
	}
	if _, _, err := s.CreateSFTPServiceToken(WithSFTPRegistration(ctx, "west", "first"), "west"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("request changed generation: %v", err)
	}
	if _, _, err := s.CreateSFTPServiceToken(ctx, "west"); err != nil {
		t.Fatalf("new service credential: %v", err)
	}
}

func TestSFTPManagementWritesRequireCurrentBrowserAndDuties(t *testing.T) {
	store := newAuthDB(t)
	s := NewSessionStore(store)
	ctx := t.Context()
	exec := func(stmt string) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO roles(name) VALUES('service-manager')")
	exec("INSERT INTO users(id,username,role) VALUES(39,'alex','service-manager')")
	exec("INSERT INTO user_role_bindings(user_id,role_name,binding_kind) VALUES(39,'service-manager','primary')")
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('service-manager','cluster:manage')")
	s.SetWorkloadPolicy(&sftpGenerationFixture{"first"}, func(string, bool) bool { return false })
	cookie, _, err := s.Create(ctx, 39)
	if err != nil {
		t.Fatal(err)
	}
	u, _, err := s.lookup(ctx, cookie)
	if err != nil {
		t.Fatal(err)
	}
	actor := WithSFTPRegistration(WithUser(ctx, u), "west", "first")
	issued, _, err := s.CreateSFTPServiceToken(actor, "west")
	if err != nil {
		t.Fatal(err)
	}
	ep := SFTPClusterEndpoint{Cluster: "west", Address: "original.example", HostKeyFingerprint: "fp"}
	if _, err := s.SetSFTPClusterEndpoint(actor, ep); err != nil {
		t.Fatal(err)
	}
	ep.Address = "replacement.example"
	deny := func(request context.Context) {
		t.Helper()
		if _, _, err := s.CreateSFTPServiceToken(request, "west"); !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("service issuance: %v", err)
		}
		if err := s.RevokeSFTPServiceToken(request, "west", issued.ID); !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("service revocation: %v", err)
		}
		if _, err := s.SetSFTPClusterEndpoint(request, ep); !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("endpoint replacement: %v", err)
		}
	}
	deny(WithUser(ctx, u))
	deny(WithMCPToken(actor, 1))
	deny(WithMCPToken(ctx, 1))
	deny(WithSFTPCaller(ctx, SFTPCaller{Cluster: "west", SessionID: 12}))
	exec("DELETE FROM role_permissions WHERE role_name='service-manager'")
	deny(actor)
	exec("INSERT INTO role_permissions(role_name,permission) VALUES('service-manager','cluster:manage')")
	if err := s.DeleteForUser(ctx, 39); err != nil {
		t.Fatal(err)
	}
	deny(actor)
	tokens, err := s.ListSFTPServiceTokens(ctx, "west")
	if err != nil || len(tokens) != 1 || tokens[0].ID != issued.ID || tokens[0].RevokedAt != nil {
		t.Fatalf("service credential changed on denied write: %+v %v", tokens, err)
	}
	if got, found, err := s.GetSFTPClusterEndpoint(ctx, "west"); err != nil || !found || got.Address != "original.example" {
		t.Fatalf("endpoint changed on denied write: %+v %v", got, err)
	}
}
