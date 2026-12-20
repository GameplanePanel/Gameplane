//go:build postgres

package main

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/audit"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestPostgresResetRefusesLiveReader(t *testing.T) {
	stores := runtimeReplicas(t)
	ctx := t.Context()
	if err := verifyDatabaseDrained(ctx, stores[0]); err == nil {
		t.Fatal("the active second replica was missed")
	}
	for _, query := range []string{
		"SELECT COUNT(*) FROM user_role_bindings",
		"SELECT COUNT(*) FROM sftp_service_tokens",
		"SELECT COUNT(*) FROM server_access_memberships",
		"SELECT COUNT(*) FROM access_template_permissions",
	} {
		reader, err := stores[1].DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err := reader.QueryRowContext(ctx, query).Scan(&n); err != nil {
			_ = reader.Rollback()
			t.Fatal(err)
		}
		tx, lockErr := stores[0].BeginAccessReset(ctx)
		if lockErr == nil {
			_ = tx.Rollback()
		}
		if err := reader.Rollback(); err != nil {
			t.Fatal(err)
		}
		if lockErr == nil {
			t.Fatalf("permitted activation with a live reader for %s", query)
		}
	}
	tx, err := stores[0].BeginAccessReset(ctx)
	if err != nil {
		t.Fatalf("failed to acquire maintenance locks after reader exited: %v", err)
	}
	_ = tx.Rollback()
}

func TestPostgresResetVerifiesCustomDump(t *testing.T) {
	service := os.Getenv("GAMEPLANE_TEST_POSTGRES_CONTAINER")
	if service == "" {
		t.Skip("CI PostgreSQL service container required")
	}
	if !regexp.MustCompile("^[a-f0-9]{12,64}$").MatchString(service) {
		t.Fatal("invalid database service container ID")
	}
	live := runtimeReplicas(t)[0]
	ctx := t.Context()
	var schema, version string
	if err := live.DB.QueryRowContext(ctx, "SELECT current_schema(),MAX(version) FROM schema_migrations").Scan(&schema, &version); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile("^gp_runtime_[a-f0-9]{12}$").MatchString(schema) {
		t.Fatal("expected an isolated panel schema")
	}
	if err := audit.New(live).WriteSyncAs(ctx, "admin", "POST", "/auth/login", "", "", 200); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"UPDATE access_reset_state SET active=0 WHERE id=1",
		"INSERT INTO management_objects VALUES ('secrets','panel','remote','uid',2,'private-sealed')",
		"INSERT INTO management_key_state VALUES (1,'current','previous')",
		"INSERT INTO users(id,username,role) VALUES (1,'admin','admin')",
		"INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind) VALUES (1,'admin','local','*','primary')",
		"INSERT INTO share_links(id,namespace,server_name,created_by,token_hash,created_at) VALUES ('old','games','survival',1,'private-old','2026-07-01T00:00:00Z')",
		"INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,seeded) VALUES (7,'local','private-seed','test','2026-07-01T00:00:00Z',1)",
	} {
		if _, err := live.DB.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	session, _, err := auth.NewSessionStore(live).Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	scopes := []reset.Scope{{Cluster: "local", Namespace: "games"}}
	dryRun := func() reset.Fence {
		t.Helper()
		report, err := reset.Inspect(ctx, live, reset.BrowserSession(session), scopes)
		if err != nil {
			t.Fatal(err)
		}
		return reset.Fence{AuditID: report.AuditID, AuditHash: report.AuditHash, Digest: report.Digest}
	}
	fence := dryRun()
	var originalHead string
	if err := live.DB.QueryRowContext(ctx, "SELECT value FROM config WHERE key='audit.head'").Scan(&originalHead); err != nil {
		t.Fatal(err)
	}
	expected := func() postgresBackup {
		t.Helper()
		want, err := expectedPostgresBackup(ctx, live, fence, scopes)
		if err != nil {
			t.Fatal(err)
		}
		want.version = version
		return want
	}
	dump := exec.CommandContext(ctx, "docker", "exec", service, "pg_dump", "-U", "postgres", "-d", "gameplane_test", "-Fc", "-n", schema)
	archive, err := dump.Output()
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"exec", "-i", service}, expected().restoreCommand(ctx).Args...)
	restore := exec.CommandContext(ctx, "docker", args...)
	restore.Stdin = bytes.NewReader(archive)
	data, err := restore.Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPostgresCopy(bytes.NewReader(data), expected(), fence); err != nil {
		t.Fatalf("valid pg_dump rejected: %v", err)
	}
	withoutHead := bytes.Replace(data, []byte("audit.head"), []byte("unrelated.key"), 1)
	if checkPostgresCopy(bytes.NewReader(withoutHead), expected(), fence) == nil {
		t.Fatal("accepted a dump missing the matching audit head record")
	}
	if _, err := live.DB.ExecContext(ctx, "UPDATE config SET value='{}' WHERE key='audit.head'"); err != nil {
		t.Fatal(err)
	}
	if _, err := expectedPostgresBackup(ctx, live, dryRun(), scopes); err == nil {
		t.Fatal("accepted a newly fenced report with a damaged live audit head")
	}
	if _, err := live.DB.ExecContext(ctx, "UPDATE config SET value=? WHERE key='audit.head'", originalHead); err != nil {
		t.Fatal(err)
	}
	wrong := fence
	wrong.AuditHash = "a different installation"
	if err := checkPostgresCopy(bytes.NewReader(data), expected(), wrong); err == nil {
		t.Fatal("a dump with the wrong audit head passed")
	}
	for _, tc := range []struct{ change, undo string }{
		{"UPDATE management_key_state SET key_id='other'", "UPDATE management_key_state SET key_id='current'"},
		{"UPDATE management_objects SET payload='rotated' WHERE name='remote'", "UPDATE management_objects SET payload='private-sealed' WHERE name='remote'"},
		{"UPDATE users SET display_name='private-alias' WHERE id=1", "UPDATE users SET display_name=NULL WHERE id=1"},
		{"UPDATE sftp_service_tokens SET seeded=0 WHERE id=7", "UPDATE sftp_service_tokens SET seeded=1 WHERE id=7"},
		{"UPDATE share_links SET created_at='2026-07-01T00:00:01Z' WHERE id='old'", "UPDATE share_links SET created_at='2026-07-01T00:00:00Z' WHERE id='old'"},
		{"INSERT INTO config(key,value,updated_at) VALUES ('auth','changed','now')", "DELETE FROM config WHERE key='auth'"},
		{"INSERT INTO sftp_passwords(user_id,hash,length,created_at) VALUES (1,'rotated',32,'now')", "DELETE FROM sftp_passwords"},
		{"UPDATE users SET sftp_username='different' WHERE id=1", "UPDATE users SET sftp_username=NULL WHERE id=1"},
	} {
		if _, err := live.DB.ExecContext(ctx, tc.change); err != nil {
			t.Fatal(err)
		}
		before := fence
		fence = dryRun()
		if before.AuditID != fence.AuditID || before.AuditHash != fence.AuditHash || before.Digest == fence.Digest ||
			checkPostgresCopy(bytes.NewReader(data), expected(), fence) == nil {
			t.Fatalf("failed to isolate a stale dump after %s", tc.change)
		}
		if _, err := live.DB.ExecContext(ctx, tc.undo); err != nil {
			t.Fatal(err)
		}
		fence = dryRun()
		if before.Digest != fence.Digest || checkPostgresCopy(bytes.NewReader(data), expected(), fence) != nil {
			t.Fatalf("reverting %s did not restore parity", tc.change)
		}
	}
	if _, err := live.DB.ExecContext(ctx, `INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,binding_kind)
		VALUES (1,'viewer','remote','games','legacy')`); err != nil {
		t.Fatal(err)
	}
	if _, err := expectedPostgresBackup(ctx, live, fence, scopes); err == nil {
		t.Fatal("accepted a stale policy digest after an unaudited grant")
	}
	fence = dryRun()
	if err := checkPostgresCopy(bytes.NewReader(data), expected(), fence); err == nil {
		t.Fatal("accepted the previous dump with a new policy digest and identical audit head")
	}
}
