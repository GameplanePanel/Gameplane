package main

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/signin"
)

func TestBootstrapArchiveInvalidAuth(t *testing.T) {
	ctx := t.Context()
	dsn := dsnIn(t)
	store := mustOpen(t, dsn)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const raw = `{"providers":[{"kind":"local","enabled":false,"Enabled":true}],"private":"never-print-this"}`
	archive := fmt.Sprintf("authRecoveryArchive-%x", sha256.Sum256([]byte(raw)))
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.DB.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO config(key,value) VALUES('auth',?)", raw)
	exec("INSERT INTO users(username,role) VALUES('taken','viewer')")
	failed := func(want string, args ...string) {
		t.Helper()
		log, err := runBootstrapContext(ctx, t, dsn, "one-time-recovery-password\n", args...)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "never-print-this") || log != "" {
			t.Fatalf("expected refusal with %q and no success message", want)
		}
		if got, ok, err := store.ConfigValue(ctx, "auth"); err != nil || !ok || got != raw {
			t.Fatal("failed recovery changed the invalid settings")
		}
	}
	failed("--enable-local-login", "--archive-invalid-auth")
	failed("--archive-invalid-auth", "--enable-local-login")
	failed("already exists", "--enable-local-login", "--archive-invalid-auth", "--username=taken", "--password-stdin")
	if _, ok, err := store.ConfigValue(ctx, archive); err != nil || ok {
		t.Fatal("failed admin recovery committed the archive")
	}
	exec("INSERT INTO config(key,value) VALUES(?,'previous')", archive)
	failed("verify", "--enable-local-login", "--archive-invalid-auth")
	if v, _, err := store.ConfigValue(ctx, archive); err != nil || v != "previous" {
		t.Fatal("overwrote an existing archive during recovery")
	}
	exec("DELETE FROM config WHERE key=?", archive)
	log, err := runBootstrap(t, dsn, "one-time-recovery-password\n", "--username=rescue", "--password-stdin", "--enable-local-login", "--archive-invalid-auth")
	if err != nil || !strings.Contains(log, archive) || strings.Contains(log, "never-print-this") {
		t.Fatalf("expected successful recovery and just the archive key: %v", err)
	}
	if got, ok, err := store.ConfigValue(ctx, archive); err != nil || !ok || got != raw {
		t.Fatal("missing original bytes")
	}
	if n, err := store.UsablePrimaryAdminCount(ctx, store.DB); err != nil || n != 1 {
		t.Fatalf("usable administrators=%d: %v", n, err)
	}
	if got, ok, err := store.ConfigValue(ctx, "auth"); err != nil || !ok || got != `{"providers":[{"name":"local","kind":"local","enabled":true}]}` {
		t.Fatal("recovery did not install local-only authentication")
	}
	exec("UPDATE config SET value=? WHERE key='auth'", raw)
	if _, err := runBootstrap(t, dsn, "", "--enable-local-login", "--archive-invalid-auth"); err != nil {
		t.Fatalf("cannot reuse an identical archive: %v", err)
	}
}

func TestBootstrapArchivePreservesValidAuth(t *testing.T) {
	ctx := t.Context()
	dsn := dsnIn(t)
	store := mustOpen(t, dsn)
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const unknown = `"future":9007199254740993`
	for _, v := range []string{
		`{"providers":[],"helmOverride":{"defaultRole":"deny"},` + unknown + `}`,
		`{"Providers":[{"kind":"local","Enabled":false,` + unknown + `}],"helmOverride":{"defaultRole":"deny"}}`,
	} {
		if _, err := store.DB.ExecContext(ctx, "INSERT INTO config(key,value) VALUES ('auth',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", v); err != nil {
			t.Fatal(err)
		}
		out, err := runBootstrap(t, dsn, "", "--enable-local-login", "--archive-invalid-auth")
		if err != nil || strings.Contains(out, "archived") {
			t.Fatalf("unexpected archive: %v", err)
		}
		got, ok, err := store.ConfigValue(ctx, "auth")
		if err != nil || !ok || !strings.Contains(got, unknown) {
			t.Fatal("failed to preserve unknown fields")
		}
		parsed, err := signin.Parse(got, true)
		if err != nil || len(parsed.Providers) != 1 || parsed.Providers[0].Kind != "local" || !parsed.Providers[0].Enabled || parsed.HelmOverride == nil || parsed.HelmOverride.DefaultRole == nil || *parsed.HelmOverride.DefaultRole != "deny" {
			t.Fatal("did not preserve the Helm policy while enabling local login")
		}
	}
	var count int
	if err := store.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM config WHERE key LIKE 'authRecoveryArchive-%'").Scan(&count); err != nil || count != 0 {
		t.Fatal("unexpected archive of a valid config")
	}
}
