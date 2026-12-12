package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/reset"
)

// verifyDatabaseDrained also covers standalone installations without a
// Deployment. External job and connection fences must remain in place.
func verifyDatabaseDrained(ctx context.Context, writer *db.Store) error {
	switch writer.Driver {
	case "sqlite":
		// db.Open caps the writer at one connection. Exclusive locking mode
		// retains the lock after COMMIT until the command closes that connection.
		var mode string
		if err := writer.DB.QueryRowContext(ctx, "PRAGMA locking_mode=EXCLUSIVE").Scan(&mode); err != nil {
			return fmt.Errorf("request exclusive SQLite access: %w", err)
		}
		if mode != "exclusive" {
			return errors.New("SQLite did not accept exclusive locking mode")
		}
		if _, err := writer.DB.ExecContext(ctx, "BEGIN EXCLUSIVE"); err != nil {
			return fmt.Errorf("acquire exclusive SQLite access: %w", err)
		}
		if _, err := writer.DB.ExecContext(ctx, "COMMIT"); err != nil {
			return fmt.Errorf("finish SQLite lock check: %w", err)
		}
	case "postgres":
		var busy bool
		err := writer.DB.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM pg_stat_activity WHERE datname=current_database()
			AND pid<>pg_backend_pid() AND COALESCE(backend_type,'client backend')='client backend')`).Scan(&busy)
		if err != nil {
			return fmt.Errorf("check PostgreSQL maintenance connections: %w", err)
		}
		if busy {
			return errors.New("close other PostgreSQL client connections to the panel database")
		}
	default:
		return errors.New("unknown access reset database driver")
	}
	return nil
}

func verifyPostgresBackup(ctx context.Context, file *os.File, live *db.Store, fence reset.Fence) error {
	var header [11]byte
	if _, err := file.ReadAt(header[:], 0); err != nil || string(header[:5]) != "PGDMP" || header[5] != 1 || header[10] != 1 {
		return errors.New("expected a custom-format pg_dump archive")
	}
	var schema, version string
	if err := live.DB.QueryRowContext(ctx, "SELECT quote_ident(current_schema()),MAX(version) FROM schema_migrations").Scan(&schema, &version); err != nil {
		return fmt.Errorf("inspect live PostgreSQL schema: %w", err)
	}
	_, migrated, err := live.ResetSchema(ctx, live.DB)
	if err != nil {
		return fmt.Errorf("inspect live PostgreSQL cutover state: %w", err)
	}
	if migrated {
		// An interrupted or repeated activation can have a newer live schema.
		version = ""
	}
	// Render COPY data to a pipe. Never connect pg_restore to a database or
	// execute SQL supplied by the archive. Use the same open file we hashed.
	cmd := exec.CommandContext(ctx, "pg_restore", "--format=custom", "--file=-", "--data-only",
		"--table=schema_migrations", "--table=audit_events", "--strict-names")
	cmd.Stdin = file
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open pg_restore output: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start pg_restore in the maintenance job: %w", err)
	}
	readErr := checkPostgresCopy(out, schema, version, fence)
	_ = out.Close()
	waitErr := cmd.Wait()
	if readErr != nil {
		return fmt.Errorf("verify pg_restore data: %w", readErr)
	}
	if waitErr != nil {
		return fmt.Errorf("finish pg_restore: %w", waitErr)
	}
	return nil
}

// checkPostgresCopy streams the default text COPY output of pg_dump -Fc.
// COPY escapes literal tabs and newlines in fields. Only IDs, hashes and
// migration filenames are interpreted, never SQL or arbitrary field text.
func checkPostgresCopy(r io.Reader, schema, expectedVersion string, fence reset.Fence) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	var head int64
	var hash, version string
	seen := map[string]bool{}
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "COPY ") {
			continue
		}
		relation, raw, ok := strings.Cut(strings.TrimPrefix(line, "COPY "), " (")
		if !ok || !strings.HasSuffix(raw, ") FROM stdin;") {
			return errors.New("unsupported PostgreSQL COPY format")
		}
		table, ok := strings.CutPrefix(relation, schema+".")
		if !ok || (table != "schema_migrations" && table != "audit_events") || seen[table] {
			return errors.New("ambiguous or unexpected PostgreSQL backup schema")
		}
		seen[table] = true
		columns := strings.Split(strings.TrimSuffix(raw, ") FROM stdin;"), ", ")
		idColumn, hashColumn, versionColumn := slices.Index(columns, "id"), slices.Index(columns, "hash"), slices.Index(columns, "version")
		if table == "audit_events" && (idColumn < 0 || hashColumn < 0) || table == "schema_migrations" && versionColumn < 0 {
			return errors.New("missing migration or audit columns in PostgreSQL backup")
		}
		complete := false
		for scanner.Scan() {
			if scanner.Text() == `\.` {
				complete = true
				break
			}
			fields := strings.Split(scanner.Text(), "\t")
			if len(fields) != len(columns) {
				return errors.New("malformed PostgreSQL backup row")
			}
			if table == "schema_migrations" {
				version = max(version, fields[versionColumn])
				continue
			}
			id, err := strconv.ParseInt(fields[idColumn], 10, 64)
			if err != nil || id <= 0 {
				return errors.New("invalid audit event ID in PostgreSQL backup")
			}
			if id > head {
				head, hash = id, fields[hashColumn]
			}
		}
		if !complete {
			return errors.New("incomplete PostgreSQL backup data")
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read PostgreSQL backup rows: %w", err)
	}
	if version == "" || (expectedVersion != "" && version != expectedVersion) {
		return errors.New("backup migration differs from the live database")
	}
	if !seen["audit_events"] || head == 0 || hash == "" || hash == `\N` || head != fence.AuditID || hash != fence.AuditHash {
		return errors.New("backup does not contain the fenced audit head")
	}
	return nil
}
