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
