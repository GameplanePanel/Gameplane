// Package main implements the Gameplane API server and bootstrap command.
package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// bootstrapAdmin seeds (or, with --force, resets) the initial admin user
// so that fresh installs don't require hand-writing SQL. It runs the same
// schema migrations and password hashing as the API itself, so a row
// created here is indistinguishable from one created via the dashboard.
//
// stdin/stderr are injected so tests can drive the command without
// touching the real os.Stdin/os.Stderr.
func bootstrapAdmin(ctx context.Context, args []string, stdin io.Reader, stderr io.Writer) error {
	var bf bootstrapFlags
	fs := flag.NewFlagSet("bootstrap-admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	bf.bind(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}

	if bf.username == "" && !bf.enableLocalLogin {
		return errors.New("--username is required")
	}
	var hash string
	if bf.username != "" {
		pw, err := resolvePassword(&bf, stdin)
		if err != nil {
			return fmt.Errorf("resolve bootstrap password: %w", err)
		}
		if len(pw) < auth.MinPasswordLen {
			return fmt.Errorf("password too short (minimum %d characters)", auth.MinPasswordLen)
		}
		hash, err = auth.HashPassword(ctx, pw)
		if err != nil {
			return fmt.Errorf("hash password: %w", err)
		}
	}
	store, err := db.Open(ctx, bf.dbDriver, bf.dbDSN)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer func() { _ = store.Close() }()
	if err := store.PrepareServing(ctx); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	tx, err := store.BeginUserManagement(ctx)
	if err != nil {
		return fmt.Errorf("begin admin update: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Account recovery and the optional provider change must succeed together.
	// Emit success messages only once the transaction is durable.
	var changes strings.Builder
	if bf.enableLocalLogin {
		if err := enableLocalLogin(ctx, tx, &changes); err != nil {
			return fmt.Errorf("enable local login: %w", err)
		}
	}
	if bf.username != "" {
		if err := bf.writeAdmin(ctx, store, tx, hash, &changes); err != nil {
			return fmt.Errorf("recover primary administrator: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit admin recovery: %w", err)
	}
	_, _ = io.WriteString(stderr, changes.String())
	return nil
}

func (bf bootstrapFlags) writeAdmin(ctx context.Context, store *db.Store, tx *sql.Tx, hash string, stderr io.Writer) error {
	display := bf.displayName
	if display == "" {
		display = bf.username
	}
	var existingID int64
	var wasSuspended int
	var pending bool
	row := tx.QueryRowContext(ctx, `SELECT u.id, u.suspended, EXISTS(SELECT 1 FROM member_account_invitations i WHERE i.user_id=u.id)
		FROM users u WHERE u.username = ?`, bf.username)
	switch err := row.Scan(&existingID, &wasSuspended, &pending); {
	case errors.Is(err, sql.ErrNoRows):
		// RETURNING id instead of LastInsertId: pgx's database/sql driver
		// has no LastInsertId, and both SQLite and Postgres support RETURNING.
		var newID int64
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO users(username, display_name, email, role, pw_hash) VALUES (?, ?, ?, 'admin', ?) RETURNING id`,
			bf.username, display, bf.email, hash,
		).Scan(&newID); err != nil {
			return fmt.Errorf("insert user: %w", err)
		}
		// Mirror the admin role into a cluster-wide role binding so RBAC
		// resolves the user's permissions (this runs after Migrate, so the
		// migration's backfill never saw this row).
		if err := store.SetClusterRoleBinding(ctx, tx, newID, scope.DefaultCluster, "admin"); err != nil {
			return fmt.Errorf("bind admin role: %w", err)
		}
		_, _ = fmt.Fprintf(stderr, "bootstrap-admin: created user %q\n", bf.username)
		return nil
	case err != nil:
		return fmt.Errorf("lookup user: %w", err)
	}

	if pending {
		return fmt.Errorf("user %q has a pending invitation. Choose a new username for recovery", bf.username)
	}
	if !bf.force {
		return fmt.Errorf("user %q already exists; pass --force to overwrite password and promote to admin", bf.username)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE users
		   SET pw_hash = ?, session_epoch = session_epoch + 1, role = 'admin', role_source = 'manual', suspended = 0, display_name = ?, email = ?, updated_at = ?
		 WHERE id = ?`,
		hash, display, bf.email, db.NowTimestamp(), existingID,
	); err != nil {
		return fmt.Errorf("update user: %w", err)
	}
	if err := store.SetClusterRoleBinding(ctx, tx, existingID, scope.DefaultCluster, "admin"); err != nil {
		return fmt.Errorf("bind admin role: %w", err)
	}
	if err := auth.NewSessionStore(store).DeleteForUserWith(ctx, tx, existingID); err != nil {
		return fmt.Errorf("end existing sessions: %w", err)
	}

	_, _ = fmt.Fprintf(stderr, "bootstrap-admin: updated user %q\n", bf.username)
	if wasSuspended != 0 {
		_, _ = fmt.Fprintf(stderr, "bootstrap-admin: lifted suspension for user %q\n", bf.username)
	}
	return nil
}

type bootstrapFlags struct {
	username         string
	password         string
	passwordStdin    bool
	email            string
	displayName      string
	force            bool
	enableLocalLogin bool
	dbDriver         string
	dbDSN            string
}

func (b *bootstrapFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&b.username, "username", "", "admin username (required unless only --enable-local-login is used)")
	fs.StringVar(&b.password, "password", "", "admin password; or set GAMEPLANE_ADMIN_PASSWORD, or use --password-stdin")
	fs.BoolVar(&b.passwordStdin, "password-stdin", false, "read password from stdin (single line)")
	fs.StringVar(&b.email, "email", "", "optional email")
	fs.StringVar(&b.displayName, "display-name", "", "optional display name (defaults to username)")
	fs.BoolVar(&b.force, "force", false, "if user exists, overwrite password and promote to admin")
	fs.BoolVar(&b.enableLocalLogin, "enable-local-login", false, "break-glass: force-enable the local provider in the auth config (usable alone, without --username)")
	fs.StringVar(&b.dbDriver, "db-driver", envOr("GAMEPLANE_DB_DRIVER", "sqlite"), "sqlite or postgres")
	fs.StringVar(&b.dbDSN, "db-dsn", envOr("GAMEPLANE_DB_DSN", "file:/data/gameplane.db?_pragma=journal_mode(WAL)"), "DSN")
}

// enableLocalLogin flips (or injects) the local provider's enabled flag
// in the persisted auth config, preserving every other provider and every
// other top-level key of the row (helmOverride included). A missing row
// already means "local enabled", so it's left absent.
func enableLocalLogin(ctx context.Context, tx *sql.Tx, stderr io.Writer) error {
	raw, ok, err := db.ConfigValueTx(ctx, tx, "auth")
	if err != nil {
		return fmt.Errorf("read auth config: %w", err)
	}
	if !ok {
		_, _ = fmt.Fprintln(stderr, "bootstrap-admin: no auth config row — local login is already enabled by default")
		return nil
	}
	// Decode only the top level, so every key other than "providers" is
	// written back byte-for-byte instead of being dropped.
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &top); err != nil {
		return fmt.Errorf("parse auth config: %w", err)
	}
	if top == nil {
		top = map[string]json.RawMessage{}
	}
	var providers []map[string]any
	if rawProviders, ok := top["providers"]; ok {
		if err := json.Unmarshal(rawProviders, &providers); err != nil {
			return fmt.Errorf("parse auth config providers: %w", err)
		}
	}
	found := false
	for _, p := range providers {
		if p == nil {
			continue
		}
		if kind, _ := p["kind"].(string); kind == "local" {
			p["enabled"] = true
			found = true
		}
	}
	if !found {
		providers = append(providers, map[string]any{
			"name": "local", "kind": "local", "enabled": true,
		})
	}
	encodedProviders, err := json.Marshal(providers)
	if err != nil {
		return fmt.Errorf("encode auth config providers: %w", err)
	}
	top["providers"] = encodedProviders
	canon, err := json.Marshal(top)
	if err != nil {
		return fmt.Errorf("encode auth config: %w", err)
	}
	// Refuse to overwrite an identity-provider change made on another API
	// replica while this command was decoding the old configuration.
	res, err := tx.ExecContext(ctx, `UPDATE config SET value = ?, updated_at = ? WHERE key = 'auth' AND value = ?`,
		string(canon), db.NowTimestamp(), raw)
	if err != nil {
		return fmt.Errorf("write auth config: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("confirm auth config write: %w", err)
	}
	if n != 1 {
		return errors.New("auth config changed concurrently; retry enabling local login")
	}
	_, _ = fmt.Fprintln(stderr, "bootstrap-admin: local login re-enabled in the auth config")
	return nil
}

// resolvePassword picks the password from exactly one source. Order of
// precedence: --password-stdin, then --password, then GAMEPLANE_ADMIN_PASSWORD.
// Combining --password-stdin with --password is rejected so an operator
// can't accidentally hash the wrong value when piping.
func resolvePassword(bf *bootstrapFlags, stdin io.Reader) (string, error) {
	if bf.passwordStdin && bf.password != "" {
		return "", errors.New("--password-stdin and --password are mutually exclusive")
	}
	if bf.passwordStdin {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read password from stdin: %w", err)
		}
		// Trim only trailing newline / CR — passwords with leading or
		// internal whitespace are valid, so don't TrimSpace here.
		return strings.TrimRight(line, "\r\n"), nil
	}
	if bf.password != "" {
		return bf.password, nil
	}
	if env := os.Getenv("GAMEPLANE_ADMIN_PASSWORD"); env != "" {
		return env, nil
	}
	return "", errors.New("password required: provide --password, --password-stdin, or GAMEPLANE_ADMIN_PASSWORD")
}
