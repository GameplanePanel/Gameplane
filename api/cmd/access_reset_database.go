package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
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

func (p postgresBackup) restoreCommand(ctx context.Context) *exec.Cmd {
	// Use only literal table selectors. The archive, live schema and
	// connection settings must never supply command-line arguments.
	cmd := exec.CommandContext(ctx, "pg_restore", "--format=custom", "--file=-", "--data-only",
		"--table=schema_migrations", "--table=audit_events", "--strict-names")
	if p.policy != nil {
		cmd.Args = append(cmd.Args, "--table=users", "--table=oidc_links", "--table=roles",
			"--table=role_permissions", "--table=user_role_bindings", "--table=config",
			"--table=api_tokens", "--table=share_links")
		if _, ok := p.policy["management_objects"]; ok {
			cmd.Args = append(cmd.Args, "--table=management_objects")
		}
		if _, ok := p.policy["management_key_state"]; ok {
			cmd.Args = append(cmd.Args, "--table=management_key_state")
		}
		if _, ok := p.policy["mcp_tokens"]; ok {
			cmd.Args = append(cmd.Args, "--table=mcp_tokens")
		}
		if _, ok := p.policy["sftp_service_tokens"]; ok {
			cmd.Args = append(cmd.Args, "--table=sftp_service_tokens", "--table=sftp_passwords", "--table=sftp_ssh_keys")
		}
		if _, ok := p.policy["sftp_cluster_endpoints"]; ok {
			cmd.Args = append(cmd.Args, "--table=sftp_cluster_endpoints")
		}
	}
	return cmd
}

func verifyPostgresBackup(ctx context.Context, file *os.File, live *db.Store, fence reset.Fence, scopes []reset.Scope) error {
	var header [11]byte
	if _, err := file.ReadAt(header[:], 0); err != nil || string(header[:5]) != "PGDMP" || header[5] != 1 || header[10] != 1 {
		return errors.New("expected a custom-format pg_dump archive")
	}
	want, err := expectedPostgresBackup(ctx, live, fence, scopes)
	if err != nil {
		return fmt.Errorf("inspect fenced PostgreSQL database: %w", err)
	}
	// Render COPY data to a pipe. Never connect pg_restore to a database or
	// execute SQL supplied by the archive. Use the same open file we hashed.
	cmd := want.restoreCommand(ctx)
	cmd.Stdin = file
	out, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open pg_restore output: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start pg_restore in the maintenance job: %w", err)
	}
	readErr := checkPostgresCopy(out, want, fence)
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

// Map pg_dump's named columns to the projection used by the live query.
func postgresCopyColumns(raw string, required []string) ([]int, int, error) {
	columns := map[string]int{}
	for name := range strings.SplitSeq(raw, ", ") {
		if len(name) >= 2 && name[0] == '"' && name[len(name)-1] == '"' {
			name = name[1 : len(name)-1]
		}
		if _, ok := columns[name]; ok {
			return nil, 0, errors.New("duplicate PostgreSQL backup column")
		}
		columns[name] = len(columns)
	}
	indexes := make([]int, len(required))
	for i, name := range required {
		index, ok := columns[name]
		if !ok {
			return nil, 0, fmt.Errorf("missing PostgreSQL backup column %s", name)
		}
		indexes[i] = index
	}
	return indexes, len(columns), nil
}

// checkPostgresCopy consumes the expected policy rows as a set, so neither
// physical row order nor COPY column order can change the result.
func checkPostgresCopy(r io.Reader, want postgresBackup, fence reset.Fence) error {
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
		table, ok := strings.CutPrefix(relation, want.schema+".")
		policy, compare := want.policy[table]
		if !ok || (table != "schema_migrations" && table != "audit_events" && !compare) || seen[table] {
			return errors.New("ambiguous or unexpected PostgreSQL backup schema")
		}
		seen[table] = true
		required := policy.columns
		switch table {
		case "schema_migrations":
			required = []string{"version"}
		case "audit_events":
			required = []string{"id", "hash"}
		}
		indexes, count, err := postgresCopyColumns(strings.TrimSuffix(raw, ") FROM stdin;"), required)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", table, err)
		}
		projected := make([]string, len(indexes))
		complete := false
		for scanner.Scan() {
			row := scanner.Text()
			if row == `\.` {
				complete = true
				break
			}
			fields := strings.SplitN(row, "\t", count+1)
			if len(fields) != count {
				return errors.New("malformed PostgreSQL backup row")
			}
			for i, index := range indexes {
				projected[i] = fields[index]
			}
			if compare {
				if table == "config" {
					switch projected[0] {
					case "auth", "authCredentialBindings", "modRegistryCredentialBindings", "audit.head", "audit.checkpoint":
					default:
						continue
					}
				}
				key := copyRowDigest(projected...)
				if !policy.rows[key] {
					return fmt.Errorf("backup table %s differs from the fenced access policy", table)
				}
				delete(policy.rows, key)
				continue
			}
			if table == "schema_migrations" {
				version = max(version, projected[0])
				continue
			}
			id, err := strconv.ParseInt(projected[0], 10, 64)
			if err != nil || id <= 0 {
				return errors.New("invalid audit event ID in PostgreSQL backup")
			}
			if id == head {
				return errors.New("duplicate audit head in PostgreSQL backup")
			}
			if id > head {
				head, hash = id, projected[1]
			}
		}
		if !complete {
			return errors.New("incomplete PostgreSQL backup data")
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read PostgreSQL backup rows: %w", err)
	}
	if version == "" || (want.version != "" && version != want.version) {
		return errors.New("backup migration differs from the live database")
	}
	for name, policy := range want.policy {
		if name == "roles" && want.version == "" && version < "029" {
			// Migration 029 adds only this reserved role to the legacy catalog.
			delete(policy.rows, copyRowDigest("@assigned-servers-only", "1"))
		}
		if !seen[name] || len(policy.rows) != 0 {
			return fmt.Errorf("backup lacks fenced policy data for %s", name)
		}
	}
	if !seen["audit_events"] || head == 0 || hash == "" || hash == `\N` || head != fence.AuditID || hash != fence.AuditHash {
		return errors.New("backup does not contain the fenced audit head")
	}
	return nil
}
