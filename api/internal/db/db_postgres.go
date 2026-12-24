//go:build postgres

package db

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// startupRetryInterval is the pause between two connection attempts while
// openPostgres waits for the database.
const startupRetryInterval = time.Second

func openPostgres(ctx context.Context, dsn string, wait time.Duration) (*Store, error) {
	connector, err := newRebindConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	db := sql.OpenDB(connector)
	// Shared by API traffic, probes and the serialized audit writer.
	db.SetMaxOpenConns(16)
	if err := pingUntilReady(ctx, db.PingContext, wait, startupRetryInterval); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{DB: db, Driver: "postgres"}, nil
}

// pingUntilReady calls ping until it succeeds, fails with an error that
// waiting cannot fix, or the next attempt would start after wait has passed.
// It returns the last error. A wait of zero means one attempt. A connection
// string that cannot be parsed fails on the first attempt and ends the wait:
// the driver parses it when it connects, and its error redacts the password.
// With a wait, no attempt outlives it: a server that accepts the connection
// and then never answers must not hold the start for ever.
func pingUntilReady(ctx context.Context, ping func(context.Context) error, wait, interval time.Duration) error {
	deadline := time.Now().Add(wait)
	if wait > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	logged := false
	for {
		err := ping(ctx)
		if err == nil || permanentConnectError(err) || ctx.Err() != nil {
			return err
		}
		if !time.Now().Add(interval).Before(deadline) {
			return err
		}
		if !logged {
			// pgx connection errors name the user, database and host, never the password.
			slog.Warn("PostgreSQL does not accept connections yet, trying again", "for", wait.String(), "err", err)
			logged = true
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(interval):
		}
	}
}

// permanentConnectError reports a connection failure that trying again does
// not fix: the server refused the login (SQLSTATE class 28), its certificate
// failed verification, or the connection settings cannot be parsed. pgx joins
// the errors of every host it tried, so one such error anywhere in the tree
// is enough.
func permanentConnectError(err error) bool {
	var certErr *tls.CertificateVerificationError
	if errors.As(err, &certErr) {
		return true
	}
	// sslmode=verify-ca checks the chain in a callback, whose x509 errors
	// arrive without the TLS wrapper.
	var unknownAuthority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	if errors.As(err, &unknownAuthority) || errors.As(err, &invalid) || errors.As(err, &hostname) {
		return true
	}
	var parseErr *pgconn.ParseConfigError
	if errors.As(err, &parseErr) {
		return true
	}
	return loginRefused(err)
}

// loginRefused reports whether any server in err's tree refused the login.
// errors.As stops at the first PgError, which can be another host's "still
// starting", so the branches of a joined error are looked at one by one.
func loginRefused(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "28") {
		return true
	}
	var joined interface{ Unwrap() []error }
	if errors.As(err, &joined) {
		for _, branch := range joined.Unwrap() {
			if loginRefused(branch) {
				return true
			}
		}
	}
	return false
}

// pgxConn is the set of database/sql driver interfaces pgx's stdlib *Conn
// implements. rebindConn embeds it so database/sql still sees every one of
// them (context-aware exec/query, transactions with options, named-value
// checking, session reset) on the wrapper.
type pgxConn interface {
	Conn() *pgx.Conn
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.NamedValueChecker
	driver.SessionResetter
}

// rebindConnector wraps pgx's connector so every connection it hands to
// database/sql rewrites `?` placeholders to `$n` (see Rebind). This is the
// one place the Postgres backend rebinds: every query issued through the
// Store's *sql.DB, including those on a *sql.Tx, passes through it.
type rebindConnector struct {
	base driver.Connector
}

func newRebindConnector(dsn string) (driver.Connector, error) {
	dc, ok := stdlib.GetDefaultDriver().(driver.DriverContext)
	if !ok {
		return nil, errors.New("pgx stdlib driver does not implement driver.DriverContext")
	}
	base, err := dc.OpenConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("pgx connector: %w", err)
	}
	return rebindConnector{base: base}, nil
}

// Connect opens one connection. The base connector parses the connection
// string again on every call, and that parse reads the CA file named by
// sslrootcert or PGSSLROOTCERT. A CA that is renewed while the API runs
// (CloudNativePG does that about every 90 days) is therefore used by the next
// new connection without a restart. Do not replace the base with a connector
// built from a parsed config (stdlib.GetConnector): that would keep the CA
// read at start, as a name from stdlib.RegisterConnConfig does (only tests
// pass one). TestConnectReadsRenewedCA guards this.
func (c rebindConnector) Connect(ctx context.Context) (driver.Conn, error) {
	// database/sql can open a replacement using the pool's lifetime context.
	// Bound that handshake even when the originating request has returned.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := c.base.Connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	pc, ok := conn.(pgxConn)
	if !ok {
		_ = conn.Close()
		return nil, fmt.Errorf("pgx connection %T lacks a required database/sql driver interface", conn)
	}
	if err := pgconn.ValidateConnectTargetSessionAttrsReadWrite(ctx, pc.Conn().PgConn()); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("check writable PostgreSQL connection: %w", err)
	}
	return rebindConn{pgxConn: pc}, nil
}

func (c rebindConnector) Driver() driver.Driver { return c.base.Driver() }

// rebindConn translates query placeholders and checks the database role
// when database/sql lends an idle connection to a new caller.
type rebindConn struct {
	pgxConn
}

// An existing connection can remain reachable after the database has been
// fenced read-only. Stale sessions and permissions must not authorize direct
// requests or streams while Kubernetes withdraws an unready API endpoint.
func (c rebindConn) ResetSession(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.pgxConn.ResetSession(ctx); err != nil {
		return err
	}
	if err := pgconn.ValidateConnectTargetSessionAttrsReadWrite(ctx, c.Conn().PgConn()); err != nil {
		// database/sql only discards a borrowed connection for ErrBadConn.
		// A replacement must pass the same check in Connect.
		return errors.Join(driver.ErrBadConn, err)
	}
	return nil
}

func (c rebindConn) Prepare(query string) (driver.Stmt, error) {
	return c.pgxConn.PrepareContext(context.Background(), Rebind("postgres", query))
}

func (c rebindConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	return c.pgxConn.PrepareContext(ctx, Rebind("postgres", query))
}

func (c rebindConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.pgxConn.ExecContext(ctx, Rebind("postgres", query), args)
}

func (c rebindConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.pgxConn.QueryContext(ctx, Rebind("postgres", query), args)
}
