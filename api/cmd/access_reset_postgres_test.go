//go:build postgres

package main

import (
	"bytes"
	"os"
	"os/exec"
	"regexp"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

func TestPostgresResetRefusesLiveReader(t *testing.T) {
	stores := runtimeReplicas(t)
	ctx := t.Context()
	if err := verifyDatabaseDrained(ctx, stores[0]); err == nil {
		t.Fatal("the active second replica was missed")
	}
	reader, err := stores[1].DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	var n int
	if err := reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM user_role_bindings").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if tx, err := stores[0].BeginAccessReset(ctx); err == nil {
		_ = tx.Rollback()
		t.Fatal("migrated while another transaction still held the legacy bindings")
	}
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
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
	if _, err := live.DB.ExecContext(ctx, `INSERT INTO audit_events(id,ts,actor,method,path,status,hash)
		VALUES (123,'now','admin','GET','/test',200,'retained')`); err != nil {
		t.Fatal(err)
	}
	dump := exec.CommandContext(ctx, "docker", "exec", service, "pg_dump", "-U", "postgres", "-d", "gameplane_test", "-Fc", "-n", schema)
	archive, err := dump.Output()
	if err != nil {
		t.Fatal(err)
	}
	restore := exec.CommandContext(ctx, "docker", "exec", "-i", service, "pg_restore", "--format=custom", "--file=-", "--data-only",
		"--table=schema_migrations", "--table=audit_events", "--strict-names")
	restore.Stdin = bytes.NewReader(archive)
	data, err := restore.Output()
	if err != nil {
		t.Fatal(err)
	}
	fence := reset.Fence{AuditID: 123, AuditHash: "retained"}
	if err := checkPostgresCopy(bytes.NewReader(data), schema, version, fence); err != nil {
		t.Fatalf("valid pg_dump rejected: %v", err)
	}
	fence.AuditHash = "a different installation"
	if err := checkPostgresCopy(bytes.NewReader(data), schema, version, fence); err == nil {
		t.Fatal("a dump with the wrong audit head passed")
	}
}
