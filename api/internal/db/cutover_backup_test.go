package db_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestSQLiteCutoverNormalizesCredentialDefaults(t *testing.T) {
	const password = "existing-fenced-admin-password"
	hash, err := auth.HashPassword(t.Context(), password)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ next, insert, change string }{
		{"013", "INSERT INTO share_links(id,namespace,server_name,created_by,token_hash,created_at) VALUES ('legacy','games','survival',1,'hash','2026-01-01T00:00:00Z')", "UPDATE share_links SET server_uid='replacement'"},
		{"017", "INSERT INTO management_objects VALUES ('secrets','panel','remote','uid',1,'sealed')", "UPDATE management_objects SET version=2 WHERE name='remote'"},
		{"026", "INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at) VALUES (7,'local','hash','test','now')", "UPDATE sftp_service_tokens SET seeded=1"},
	} {
		t.Run("before-"+tc.next, func(t *testing.T) {
			ctx := t.Context()
			s, err := db.Open(ctx, "sqlite", filepath.Join(t.TempDir(), "predecessor.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			db.PrepareAccessSchemaBefore(t, s, tc.next)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := s.DB.ExecContext(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			exec("INSERT INTO users(id,username,role,pw_hash) VALUES (1,'root','admin',?)", hash)
			exec("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace) VALUES (1,'admin','local','*')")
			exec(tc.insert)
			report, err := reset.Inspect(ctx, s, reset.LocalPassword("root", password), nil)
			if err != nil {
				t.Fatal(err)
			}
			fence := reset.Fence{Digest: report.Digest}
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			if _, err := fence.VerifySnapshot(ctx, s.DB, true, nil); err != nil {
				t.Fatalf("credential defaults changed the fenced policy: %v", err)
			}
			exec(tc.change)
			if _, err := fence.VerifySnapshot(ctx, s.DB, true, nil); err == nil {
				t.Fatal("accepted a different credential binding after migration")
			}
		})
	}
}

func TestSQLiteCutoverBackupMatchesUnreportedPolicy(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	s, err := db.Open(ctx, "sqlite", filepath.Join(dir, "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db.PrepareAccessPredecessor(t, s)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := s.DB.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	const token = "cutover-session"
	hash := sha256.Sum256([]byte(token))
	exec("INSERT INTO users(id,username,role,pw_hash) VALUES (1,'root','admin','private-hash')")
	exec("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace) VALUES (1,'admin','local','*')")
	exec("INSERT INTO sessions(token,user_id,csrf_token,expires_at) VALUES (?,1,'csrf',?)", hex.EncodeToString(hash[:]), time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	if err := audit.New(s).WriteSyncAs(ctx, "root", "POST", "/auth/login", "", "", 200); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO users(id,username,role) VALUES (2,'alex','custom')")
	exec("INSERT INTO roles(name) VALUES ('custom')")
	exec("INSERT INTO management_objects VALUES ('secrets','panel','remote','uid',2,'private-sealed')")
	exec("INSERT INTO management_key_state VALUES (1,'current','previous')")
	exec("INSERT INTO role_permissions(role_name,permission) VALUES ('custom','*'),('custom','servers:write')")
	exec("INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace) VALUES (2,'custom','local','*'),(2,'viewer','offline','games')")
	scopes := []reset.Scope{{Cluster: "offline", Registration: "remote-uid", Namespace: "*", Unknown: true}}
	exec("INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,seeded) VALUES (7,'local','private-seed','test','2026-07-01T00:00:00Z',1)")
	exec("INSERT INTO share_links(id,namespace,server_name,created_by,token_hash,created_at) VALUES ('old','games','survival',1,'private-old','2026-07-01T00:00:00Z')")
	backup := filepath.Join(dir, "backup.db")
	exec("VACUUM INTO ?", backup)
	inspect := func() reset.Fence {
		t.Helper()
		report, err := reset.Inspect(ctx, s, reset.BrowserSession(token), scopes)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(report)
		if err != nil || strings.Contains(string(body), "private-") {
			t.Fatalf("dry run exposed credential material or failed to encode: %v", err)
		}
		if len(report.People) != 2 || !slices.Equal(report.People[1].Permissions, []string{"servers:write"}) || len(report.People[1].MissingViews) == 0 {
			t.Fatalf("custom wildcard suppressed the real view requirements: %+v", report.People)
		}
		if !slices.ContainsFunc(report.Items, func(it reset.Item) bool {
			return it.Subject == 2 && it.Unknown && it.Namespace == "games" && it.Registration == "remote-uid" && it.NamespaceUID == ""
		}) {
			t.Fatal("lost the registration identity for an offline exact namespace")
		}
		return reset.Fence{AuditID: report.AuditID, AuditHash: report.AuditHash, Digest: report.Digest}
	}
	original := inspect()
	for _, phase := range []string{"predecessor", "inactive"} {
		if phase == "inactive" {
			if err := s.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := reset.VerifySQLiteBackup(ctx, s, backup, original, scopes); err != nil {
			t.Fatalf("%s matching backup: %v", phase, err)
		}
		for _, tc := range []struct{ name, change, undo string }{
			{"standalone Secret", "UPDATE management_objects SET payload='rotated' WHERE name='remote'", "UPDATE management_objects SET payload='private-sealed' WHERE name='remote'"},
			{"standalone key state", "UPDATE management_key_state SET previous_key_id='other'", "UPDATE management_key_state SET previous_key_id='previous'"},
			{"password", "UPDATE users SET pw_hash='private-other' WHERE id=1", "UPDATE users SET pw_hash='private-hash' WHERE id=1"},
			{"default SFTP login", "UPDATE users SET display_name='private-alias' WHERE id=1", "UPDATE users SET display_name=NULL WHERE id=1"},
			{"service seed", "UPDATE sftp_service_tokens SET seeded=0 WHERE id=7", "UPDATE sftp_service_tokens SET seeded=1 WHERE id=7"},
			{"legacy link cutoff", "UPDATE share_links SET created_at='2026-07-01T00:00:01Z' WHERE id='old'", "UPDATE share_links SET created_at='2026-07-01T00:00:00Z' WHERE id='old'"},
			{"unused role", "DELETE FROM role_permissions WHERE role_name='operator' AND permission='servers:read'", "INSERT INTO role_permissions VALUES ('operator','servers:read')"},
			{"login mapping", "INSERT INTO oidc_links(user_id,issuer,subject) VALUES (1,'issuer','private-subject')", "DELETE FROM oidc_links"},
			{"provider settings", "INSERT INTO config(key,value,updated_at) VALUES ('auth','private-config','now')", "DELETE FROM config WHERE key='auth'"},
			{"MCP credential", "INSERT INTO mcp_tokens(id,user_id,name,digest,prefix,session_epoch,created_at,expires_at) VALUES (11,1,'test','private-token','token',0,'now','soon')", "DELETE FROM mcp_tokens"},
			{"SFTP service", "INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at) VALUES (12,'local','private-service','test','now')", "DELETE FROM sftp_service_tokens WHERE id=12"},
			{"share", "INSERT INTO share_links(id,namespace,server_name,created_by,token_hash,created_at,server_uid) VALUES ('share','games','survival',1,'private-share','now','uid')", "DELETE FROM share_links WHERE id='share'"},
		} {
			exec(tc.change)
			f := inspect()
			if f.AuditID != original.AuditID || f.AuditHash != original.AuditHash || f.Digest == original.Digest {
				t.Errorf("%s %s was missed without an audit event", phase, tc.name)
			}
			if err := reset.VerifySQLiteBackup(ctx, s, backup, f, scopes); err == nil {
				t.Errorf("%s %s: verified a stale backup", phase, tc.name)
			}
			exec(tc.undo)
		}
		if inspect().Digest != original.Digest {
			t.Fatalf("%s did not reproduce the original fenced input", phase)
		}
	}
}

func checkRecoveryCredentials(t *testing.T, s *db.Store, cookie reset.Credential, scopes []reset.Scope, stable reset.RecoveryCheckpoint) {
	t.Helper()
	ctx := t.Context()
	const pending = "INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,token_hash,targets) VALUES (2,1,'','','','',0,'private-setup','[]')"
	legacy := stable
	legacy.Version = 0
	if legacy.Verify(legacy) == nil || stable.Verify(legacy) == nil {
		t.Fatal("an unversioned checkpoint cannot verify credential state")
	}
	for _, tc := range []struct{ name, create, revoke, cleanup string }{
		{"management key", "INSERT INTO management_key_state VALUES (1,'current','previous')", "UPDATE management_key_state SET previous_key_id='older'", "DELETE FROM management_key_state WHERE singleton=1"},
		{"password", "UPDATE users SET pw_hash='private-hash' WHERE id=2", "UPDATE users SET pw_hash='private-new' WHERE id=2", "UPDATE users SET pw_hash=NULL WHERE id=2"},
		{"session epoch", "UPDATE users SET session_epoch=1 WHERE id=2", "UPDATE users SET session_epoch=2 WHERE id=2", "UPDATE users SET session_epoch=0 WHERE id=2"},
		{"login", "UPDATE users SET sftp_username='private-login' WHERE id=2", "UPDATE users SET sftp_username='private-other' WHERE id=2", "UPDATE users SET sftp_username=NULL WHERE id=2"},
		{"default SFTP login", "UPDATE users SET display_name='private-default' WHERE id=2", "UPDATE users SET display_name='private-other' WHERE id=2", "UPDATE users SET display_name=NULL WHERE id=2"},
		{"OIDC", "INSERT INTO oidc_links(user_id,issuer,subject) VALUES (2,'issuer','private-sub')", "UPDATE oidc_links SET user_id=3", "DELETE FROM oidc_links"},
		{"providers", "INSERT INTO config(key,value,updated_at) VALUES ('auth','private-config','now')", "UPDATE config SET value='other' WHERE key='auth'", "DELETE FROM config WHERE key='auth'"},
		{"provider recipients", "INSERT INTO config(key,value,updated_at) VALUES ('authCredentialBindings','private-recipients','now')", "UPDATE config SET value='changed' WHERE key='authCredentialBindings'", "DELETE FROM config WHERE key='authCredentialBindings'"},
		{"registry recipients", "INSERT INTO config(key,value,updated_at) VALUES ('modRegistryCredentialBindings','private-recipients','now')", "UPDATE config SET value='changed' WHERE key='modRegistryCredentialBindings'", "DELETE FROM config WHERE key='modRegistryCredentialBindings'"},
		{"MCP", "INSERT INTO mcp_tokens(id,user_id,name,digest,prefix,session_epoch,created_at,expires_at) VALUES (42,2,'test','private-mcp','prefix',0,'now','soon')", "UPDATE mcp_tokens SET revoked_at='now'", "DELETE FROM mcp_tokens"},
		{"SFTP password", "INSERT INTO sftp_passwords(user_id,hash,length,created_at) VALUES (2,'private-sftp',32,'now')", "UPDATE sftp_passwords SET hash='private-replaced'", "DELETE FROM sftp_passwords"},
		{"SFTP key", "INSERT INTO sftp_ssh_keys(id,user_id,name,public_key,fingerprint,created_at) VALUES (43,2,'test','private-key','fingerprint','now')", "UPDATE sftp_ssh_keys SET user_id=3", "DELETE FROM sftp_ssh_keys"},
		{"SFTP service token", "INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,registration_uid) VALUES (44,'remote','private-service','prefix','now','reg2')", "UPDATE sftp_service_tokens SET revoked_at='now'", "DELETE FROM sftp_service_tokens"},
		{"SFTP seed", "INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,seeded) VALUES (7,'local','private-seed','test','2026-07-01T00:00:00Z',1)", "UPDATE sftp_service_tokens SET seeded=0 WHERE id=7", "DELETE FROM sftp_service_tokens WHERE id=7"},
		{"SFTP endpoint", "INSERT INTO sftp_cluster_endpoints(cluster,address,host_key_fingerprint,updated_at,registration_uid) VALUES ('remote','test','private-host','now','reg2')", "UPDATE sftp_cluster_endpoints SET registration_uid='new'", "DELETE FROM sftp_cluster_endpoints"},
		{"member setup", "INSERT INTO member_account_invitations(user_id,issuer_id,registration_uid,namespace_uid,server_uid,email,session_epoch,token_hash) VALUES (2,1,'cluster1','ns1','server1','',0,'private-setup')", "UPDATE member_account_invitations SET token_hash=NULL", "DELETE FROM member_account_invitations"},
		{"account role", pending, "UPDATE member_account_invitations SET primary_role='admin'", "DELETE FROM member_account_invitations"},
		{"account targets", pending, `UPDATE member_account_invitations SET targets='[{"serverUid":"different"}]'`, "DELETE FROM member_account_invitations"},
		{"setup issuer", pending, "UPDATE member_account_invitations SET token_issuer_id=3", "DELETE FROM member_account_invitations"},
		{"setup expiry", pending, "UPDATE member_account_invitations SET expires_at=123", "DELETE FROM member_account_invitations"},
		{"share link", "INSERT INTO share_links(id,namespace,server_name,created_by,token_hash,created_at,server_uid) VALUES ('share','games','survival',2,'private-share','now','server1')", "UPDATE share_links SET revoked_at='now'", "DELETE FROM share_links"},
		{"legacy link cutoff", "INSERT INTO share_links(id,namespace,server_name,created_by,token_hash,created_at) VALUES ('old','games','survival',1,'private-old','2026-07-01T00:00:00Z')", "UPDATE share_links SET created_at='2026-07-01T00:00:01Z' WHERE id='old'", "DELETE FROM share_links WHERE id='old'"},
		{"audit visibility", "INSERT INTO audit_scope_targets(event_id,registration_uid,namespace_uid,server_uid,operation,subject) SELECT MIN(id),'reg','ns','uid','private-event','private-target' FROM audit_events", "UPDATE audit_scope_targets SET registration_uid='other' WHERE operation='private-event'", "DELETE FROM audit_scope_targets WHERE operation='private-event'"},
		{"setup email match", pending, "UPDATE users SET email='' WHERE id=2", "DELETE FROM member_account_invitations WHERE user_id=2"},
	} {
		change := func(query string) reset.RecoveryCheckpoint {
			t.Helper()
			if _, err := s.DB.ExecContext(ctx, query); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			got, err := reset.Checkpoint(ctx, s, cookie, scopes)
			if err != nil {
				t.Fatalf("%s checkpoint: %v", tc.name, err)
			}
			data, err := json.Marshal(got)
			if err != nil || strings.Contains(string(data), "private-") {
				t.Fatalf("%s exposed credentials or could not encode the checkpoint: %v", tc.name, err)
			}
			return got
		}
		issued := change(tc.create)
		if issued.Verify(stable) == nil || change(tc.revoke).Verify(issued) == nil {
			t.Fatalf("%s change passed verification with the same audit head", tc.name)
		}
		if err := change(tc.cleanup).Verify(stable); err != nil {
			t.Fatalf("%s restored: %v", tc.name, err)
		}
	}
}
