package reset

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestAuthorizationVersionCoversPoliciesWithoutSignInMetadata(t *testing.T) {
	ctx := t.Context()
	s, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tx, err := s.BeginUserManagement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	read := func() string {
		t.Helper()
		got, err := AuthorizationVersion(ctx, tx)
		if err != nil || len(got) != 64 {
			t.Fatalf("invalid authorization version: %v", err)
		}
		return got
	}
	version := read()
	for _, change := range []struct {
		query          string
		changesVersion bool
	}{
		{"INSERT INTO users(id,username,role) VALUES(1,'one','viewer'),(2,'two','admin')", true},
		{"INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind) VALUES(1,'viewer','local','*','primary')", true},
		{"UPDATE users SET last_sign_in_at='2026-10-01T00:00:00Z',pw_hash='rotated' WHERE id=1", false},
		{"UPDATE users SET role_source='sso_pending' WHERE id=1", true},
		{"UPDATE users SET suspended=1 WHERE id=1", true},
		{"INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES(1,2,'reg','ns','server','',0)", true},
		{"UPDATE member_account_invitations SET token_hash='renewed',expires_at=120 WHERE user_id=1", false},
		{"UPDATE server_access_roles SET grants='[]' WHERE id='viewer'", true},
		{"INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants) VALUES(1,'local','games','server','reg','ns','uid','[]')", true},
		{"INSERT INTO server_access_member_roles VALUES(1,'reg','ns','uid','viewer')", true},
		{"INSERT INTO access_blocks(id,subject_user,cluster,registration_uid,namespace,namespace_uid,action,selectors) VALUES('hold',1,'local','reg','games','ns','server.view','[]')", true},
		{"INSERT INTO access_template_suspensions(registration_uid,namespace_uid,server_uid,template_identity,permission_id,approval_epoch) VALUES('reg','ns','uid','module','status',1)", true},
		{"UPDATE access_reset_state SET revision=revision+1 WHERE id=1", true},
	} {
		if _, err := tx.ExecContext(ctx, change.query); err != nil {
			t.Fatalf("%s: %v", change.query, err)
		}
		next := read()
		if (next != version) != change.changesVersion || read() != next {
			t.Fatalf("unexpected version transition for %q", change.query)
		}
		version = next
	}
}
