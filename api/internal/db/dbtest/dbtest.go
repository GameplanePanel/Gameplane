// Package dbtest opens the migrated stores the API's tests run on.
//
// By default every store is SQLite, on the DSN the test asks for. When
// GAMEPLANE_TEST_POSTGRES_DSN is set (in a binary built with -tags postgres),
// the same tests run on PostgreSQL instead, each store in a throwaway schema
// of that server. The `api (postgres)` CI job uses this to run the whole API
// suite on both databases.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

const postgresDSNEnv = "GAMEPLANE_TEST_POSTGRES_DSN"

// postgresMaxConns bounds each store's pool. Tests run in parallel against one
// server, whose default limit is 100 connections.
const postgresMaxConns = 4

// Open returns a migrated store that is closed when the test ends. sqliteDSN is
// used only on SQLite; a PostgreSQL store always gets a schema of its own.
func Open(ctx context.Context, t testing.TB, sqliteDSN string) *db.Store {
	t.Helper()
	store, closeStore, err := OpenContext(ctx, sqliteDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := closeStore(); err != nil {
			t.Errorf("close test store: %v", err)
		}
	})
	return store
}

// OpenContext is Open for a TestMain, which has no testing.TB. The caller runs
// the returned function once the store is no longer used.
func OpenContext(ctx context.Context, sqliteDSN string) (*db.Store, func() error, error) {
	if dsn := os.Getenv(postgresDSNEnv); dsn != "" {
		return openPostgresSchema(ctx, dsn)
	}
	store, err := db.Open(ctx, "sqlite", sqliteDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("open sqlite test store: %w", err)
	}
	if err := store.Migrate(ctx); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("migrate sqlite test store: %w", err), store.Close())
	}
	return store, store.Close, nil
}

func openPostgresSchema(ctx context.Context, dsn string) (*db.Store, func() error, error) {
	schemaDSN, drop, err := createSchema(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	store, err := db.Open(ctx, "postgres", schemaDSN)
	if err != nil {
		return nil, nil, errors.Join(fmt.Errorf("open test schema: %w", err), drop())
	}
	store.DB.SetMaxOpenConns(postgresMaxConns)
	closeStore := func() error { return errors.Join(store.Close(), drop()) }
	if err := store.Migrate(ctx); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("migrate test schema: %w", err), closeStore())
	}
	return store, closeStore, nil
}

// createSchema makes an empty schema on the test server and returns a DSN
// that points at it, with the function that drops it again.
func createSchema(ctx context.Context, dsn string) (string, func() error, error) {
	admin, err := db.Open(ctx, "postgres", dsn)
	if err != nil {
		return "", nil, fmt.Errorf("open postgres test server: %w", err)
	}
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", nil, errors.Join(fmt.Errorf("name test schema: %w", err), admin.Close())
	}
	schema := "gp_dbtest_" + hex.EncodeToString(suffix[:])
	if _, err := admin.DB.ExecContext(ctx, "CREATE SCHEMA "+schema); err != nil {
		return "", nil, errors.Join(fmt.Errorf("create test schema: %w", err), admin.Close())
	}
	drop := func() error {
		_, err := admin.DB.ExecContext(context.WithoutCancel(ctx), "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			err = fmt.Errorf("drop test schema: %w", err)
		}
		return errors.Join(err, admin.Close())
	}
	return withSearchPath(dsn, schema), drop, nil
}

// Target returns the driver and the DSN of an empty database, not migrated,
// for a command under test that opens its own store, such as bootstrap-admin.
// sqliteDSN is returned as it is on SQLite; on PostgreSQL the DSN points at a
// schema of its own, dropped when the test ends.
func Target(ctx context.Context, t testing.TB, sqliteDSN string) (driver, dsn string) {
	t.Helper()
	server := os.Getenv(postgresDSNEnv)
	if server == "" {
		return "sqlite", sqliteDSN
	}
	dsn, drop, err := createSchema(ctx, server)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := drop(); err != nil {
			t.Errorf("drop test schema: %v", err)
		}
	})
	return "postgres", dsn
}

// withSearchPath points every pooled connection at schema. pgx passes unknown
// DSN settings through as session parameters.
func withSearchPath(dsn, schema string) string {
	switch {
	case !strings.Contains(dsn, "://"):
		return dsn + " search_path=" + schema
	case strings.Contains(dsn, "?"):
		return dsn + "&search_path=" + schema
	default:
		return dsn + "?search_path=" + schema
	}
}

// DropTable removes table so that every later statement on it fails.
func DropTable(ctx context.Context, t testing.TB, store *db.Store, table string) {
	t.Helper()
	stmt := "DROP TABLE " + table
	if store.Driver == "postgres" {
		// SQLite leaves foreign keys pointing at a dropped table; PostgreSQL
		// refuses the drop unless they go too.
		stmt += " CASCADE"
	}
	exec(ctx, t, store, stmt)
}

// RejectWrites makes every write matching event ("INSERT", "DELETE",
// "UPDATE OF email") on table fail with message. when is an optional condition
// on the NEW or OLD row, in SQL both databases accept. Call the returned
// function to allow retries in the same store.
func RejectWrites(ctx context.Context, t testing.TB, store *db.Store, event, table, when, message string) func() {
	t.Helper()
	quoted := "'" + strings.ReplaceAll(message, "'", "''") + "'"
	statement := "SELECT RAISE(ABORT, " + quoted + ")"
	if store.Driver == "postgres" {
		statement = "RAISE EXCEPTION USING MESSAGE = " + quoted
	}
	return rowTrigger(ctx, t, store, "BEFORE", event, table, when, statement)
}

// AfterWrite runs statement after each matching row, in the writer's
// transaction. The returned function removes the trigger. Use only trusted
// fixture SQL, without a trailing semicolon.
func AfterWrite(ctx context.Context, t testing.TB, store *db.Store, event, table, when, statement string) func() {
	t.Helper()
	return rowTrigger(ctx, t, store, "AFTER", event, table, when, statement)
}

func rowTrigger(ctx context.Context, t testing.TB, store *db.Store, timing, event, table, when, statement string) func() {
	t.Helper()
	if when != "" {
		when = " WHEN (" + when + ")"
	}
	name := strings.ToLower(timing + "_" + strings.NewReplacer(" ", "_", ",", "").Replace(event) + "_" + table)
	trigger := "CREATE TRIGGER " + name + " " + timing + " " + event + " ON " + table
	if store.Driver != "postgres" {
		exec(ctx, t, store, trigger+when+" BEGIN "+statement+"; END")
		return func() {
			t.Helper()
			exec(ctx, t, store, "DROP TRIGGER "+name)
		}
	}
	exec(ctx, t, store, "CREATE FUNCTION "+name+"() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN "+statement+"; RETURN NULL; END $$")
	exec(ctx, t, store, trigger+" FOR EACH ROW"+when+" EXECUTE FUNCTION "+name+"()")
	return func() {
		t.Helper()
		exec(ctx, t, store, "DROP TRIGGER "+name+" ON "+table)
		exec(ctx, t, store, "DROP FUNCTION "+name+"()")
	}
}

func exec(ctx context.Context, t testing.TB, store *db.Store, stmt string) {
	t.Helper()
	if _, err := store.DB.ExecContext(ctx, stmt); err != nil {
		t.Fatalf("%s: %v", stmt, err)
	}
}
