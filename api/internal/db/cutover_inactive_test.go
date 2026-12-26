package db_test

import (
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

// Both real drivers rehearse an interrupted migration. Change only one
// decision at a time, independently of the original audit and fence.
func checkInactiveCutover(t *testing.T, s *db.Store, credential reset.Credential, scopes []reset.Scope, f reset.Fence) {
	t.Helper()
	ctx := t.Context()
	for _, tc := range []struct{ name, change, undo string }{
		{"base role", "UPDATE server_access_roles SET grants=replace(grants,'events.view','power.stop') WHERE id='viewer'", "UPDATE server_access_roles SET grants=replace(grants,'power.stop','events.view') WHERE id='viewer'"},
		{"extra role", "INSERT INTO server_access_roles(id,name,grants) VALUES ('extra','Extra','[]')", "DELETE FROM server_access_roles WHERE id='extra'"},
		{"direct membership", `INSERT INTO server_access_memberships(user_id,cluster,namespace,server_name,registration_uid,namespace_uid,server_uid,grants)
			VALUES (2,'local','games','survival','cluster1','ns1','server1','[{"action":"server.view"}]')`, "DELETE FROM server_access_memberships WHERE user_id=2"},
		{"workload binding", "UPDATE user_role_bindings SET binding_kind='workload',registration_uid='unreviewed' WHERE user_id=3 AND cluster='remote'", "UPDATE user_role_bindings SET binding_kind='legacy',registration_uid='' WHERE user_id=3 AND cluster='remote'"},
		{"template contribution", "INSERT INTO access_template_contributions VALUES ('game','viewer','extra','declared')", "DELETE FROM access_template_contributions WHERE template_identity='game'"},
		{"invitation", "INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch) VALUES (2,1,'reg','ns','uid','',0)", "DELETE FROM member_account_invitations WHERE user_id=2"},
		{"SFTP registration", "INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,registration_uid) VALUES (7,'remote','digest','test','now','unreviewed')", "DELETE FROM sftp_service_tokens WHERE id=7"},
		{"previous boundary", "UPDATE access_reset_state SET recovery_point='stale' WHERE id=1", "UPDATE access_reset_state SET recovery_point='' WHERE id=1"},
	} {
		exec := func(sql string) {
			t.Helper()
			res, err := s.DB.ExecContext(ctx, sql)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if n, err := res.RowsAffected(); err != nil || n != 1 {
				t.Fatalf("%s: expected one retained row, changed %d: %v", tc.name, n, err)
			}
		}
		exec(tc.change)
		if _, err := reset.Inspect(ctx, s, credential, scopes); err == nil || !strings.Contains(err.Error(), "inactive database") {
			t.Fatalf("%s: dry run did not reject unexpected policy: %v", tc.name, err)
		}
		if changed, err := reset.Activate(ctx, s, credential, scopes, f, f.BackupSHA256); changed || err == nil || !strings.Contains(err.Error(), "inactive database") {
			t.Fatalf("%s: activation did not reject unexpected policy: %v", tc.name, err)
		}
		exec(tc.undo)
		if report, err := reset.Inspect(ctx, s, credential, scopes); err != nil || report.Digest != f.Digest {
			t.Fatalf("%s: failed activation changed the original fence: %v", tc.name, err)
		}
	}
}
