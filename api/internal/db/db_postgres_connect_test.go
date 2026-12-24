//go:build postgres

package db

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql/driver"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// testCA is a throwaway certificate authority for the TLS tests below.
type testCA struct {
	pem  []byte
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, name string) testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return testCA{pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), cert: cert, key: key}
}

// serverCert issues a certificate for a server on 127.0.0.1.
func (ca testCA) serverCert(t *testing.T) *tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "database"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// tlsOnlyServer answers the PostgreSQL TLS request and completes the TLS
// handshake with its current certificate, then closes the connection. That is
// all a client needs to accept or refuse the server's certificate.
type tlsOnlyServer struct {
	addr string
	cert atomic.Pointer[tls.Certificate]
}

func startTLSOnlyServer(t *testing.T, cert *tls.Certificate) *tlsOnlyServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := &tlsOnlyServer{addr: listener.Addr().String()}
	server.cert.Store(cert)
	config := &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return server.cert.Load(), nil
		},
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
				// SSLRequest: length 8, code 80877103.
				request := make([]byte, 8)
				if _, err := io.ReadFull(conn, request); err != nil {
					return
				}
				if _, err := conn.Write([]byte{'S'}); err != nil {
					return
				}
				secured := tls.Server(conn, config)
				if err := secured.Handshake(); err != nil {
					return
				}
				// Let the client finish its side before the close.
				_, _ = secured.Read(make([]byte, 1))
			}()
		}
	}()
	return server
}

// certificateRefused opens one connection through connector and reports
// whether the client refused the server's certificate. The connection itself
// never succeeds: the server speaks no PostgreSQL after the handshake.
func certificateRefused(t *testing.T, connector driver.Connector) bool {
	t.Helper()
	conn, err := connector.Connect(t.Context())
	if err == nil {
		_ = conn.Close()
		t.Fatal("connection to a server that speaks no PostgreSQL succeeded")
	}
	var certErr *tls.CertificateVerificationError
	refused := errors.As(err, &certErr)
	if refused != permanentConnectError(err) {
		t.Fatalf("permanentConnectError = %v for %v", !refused, err)
	}
	return refused
}

func TestConnectReadsRenewedCA(t *testing.T) {
	oldCA, newCA := newTestCA(t, "old CA"), newTestCA(t, "new CA")

	for _, source := range []string{"sslrootcert in the connection string", "PGSSLROOTCERT"} {
		t.Run(source, func(t *testing.T) {
			server := startTLSOnlyServer(t, oldCA.serverCert(t))
			caFile := filepath.Join(t.TempDir(), "ca.crt")
			if err := os.WriteFile(caFile, oldCA.pem, 0o600); err != nil {
				t.Fatal(err)
			}
			dsn := "postgres://panel@" + server.addr + "/panel?sslmode=verify-full&connect_timeout=5"
			if source == "PGSSLROOTCERT" {
				t.Setenv("PGSSLROOTCERT", caFile)
			} else {
				dsn += "&sslrootcert=" + url.QueryEscape(caFile)
			}
			connector, err := newRebindConnector(dsn)
			if err != nil {
				t.Fatal(err)
			}

			if certificateRefused(t, connector) {
				t.Fatal("certificate of the first CA refused while the file holds that CA")
			}
			// The server moves to a certificate of the new CA before the
			// client has the new CA file: this connection must be refused.
			server.cert.Store(newCA.serverCert(t))
			if !certificateRefused(t, connector) {
				t.Fatal("certificate of an unknown CA accepted")
			}
			// The file is replaced while the connector stays the same.
			if err := os.WriteFile(caFile, newCA.pem, 0o600); err != nil {
				t.Fatal(err)
			}
			if certificateRefused(t, connector) {
				t.Fatal("the renewed CA file was not read for a new connection")
			}
		})
	}
}

func TestPingUntilReady(t *testing.T) {
	notReady := errors.New("connection refused")
	refusedLogin := fmt.Errorf("connect: %w", &pgconn.PgError{Code: "28P01"})
	tests := []struct {
		name      string
		failures  int
		failWith  error
		wait      time.Duration
		wantCalls int
		wantErr   error
	}{
		{name: "ready at once", wait: time.Minute, wantCalls: 1},
		{name: "ready after three failures", failures: 3, failWith: notReady, wait: time.Minute, wantCalls: 4},
		{name: "no wait means one attempt", failures: 5, failWith: notReady, wantCalls: 1, wantErr: notReady},
		{name: "refused login is not tried again", failures: 5, failWith: refusedLogin, wait: time.Minute, wantCalls: 1, wantErr: refusedLogin},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := pingUntilReady(t.Context(), func(context.Context) error {
				calls++
				if calls <= tc.failures {
					return tc.failWith
				}
				return nil
			}, tc.wait, time.Millisecond)
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) || calls != tc.wantCalls {
				t.Fatalf("err = %v after %d calls, want %v after %d", err, calls, tc.wantErr, tc.wantCalls)
			}
		})
	}

	t.Run("gives up when the wait is over", func(t *testing.T) {
		calls := 0
		start := time.Now()
		err := pingUntilReady(t.Context(), func(context.Context) error {
			calls++
			return notReady
		}, 200*time.Millisecond, 20*time.Millisecond)
		if !errors.Is(err, notReady) || calls < 2 || time.Since(start) > 5*time.Second {
			t.Fatalf("err = %v after %d calls and %s", err, calls, time.Since(start))
		}
	})

	t.Run("an attempt that never answers ends with the wait", func(t *testing.T) {
		start := time.Now()
		err := pingUntilReady(t.Context(), func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, 200*time.Millisecond, 20*time.Millisecond)
		if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
			t.Fatalf("err = %v after %s", err, time.Since(start))
		}
	})

	t.Run("stops when the context ends", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		err := pingUntilReady(ctx, func(context.Context) error {
			calls++
			cancel()
			return notReady
		}, time.Minute, time.Minute)
		if !errors.Is(err, notReady) || calls != 1 {
			t.Fatalf("err = %v after %d calls", err, calls)
		}
	})
}

func TestPermanentConnectError(t *testing.T) {
	_, parseErr := pgx.ParseConfig("postgres://panel@database/panel?sslmode=not-a-mode")
	if parseErr == nil {
		t.Fatal("invalid connection string parsed")
	}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"wrong password", &pgconn.PgError{Code: "28P01"}, true},
		{"login refused by pg_hba.conf", fmt.Errorf("connect: %w", &pgconn.PgError{Code: "28000"}), true},
		{"database starting up", &pgconn.PgError{Code: "57P03"}, false},
		{"too many connections", &pgconn.PgError{Code: "53300"}, false},
		{"certificate failed verification", fmt.Errorf("tls error: %w", &tls.CertificateVerificationError{Err: errors.New("unknown authority")}), true},
		{"connection string cannot be parsed", parseErr, true},
		{"unknown authority without the TLS wrapper (verify-ca)", fmt.Errorf("tls error: %w", x509.UnknownAuthorityError{}), true},
		{"expired certificate without the TLS wrapper", fmt.Errorf("tls error: %w", x509.CertificateInvalidError{Reason: x509.Expired}), true},
		{"wrong host name without the TLS wrapper", fmt.Errorf("tls error: %w", x509.HostnameError{Host: "db"}), true},
		{"second host refuses the login", errors.Join(fmt.Errorf("host a: %w", &pgconn.PgError{Code: "57P03"}), fmt.Errorf("host b: %w", &pgconn.PgError{Code: "28P01"})), true},
		{"second host fails verification", fmt.Errorf("connect: %w", errors.Join(&pgconn.PgError{Code: "57P03"}, &tls.CertificateVerificationError{Err: errors.New("unknown authority")})), true},
		{"every host still starting", errors.Join(&pgconn.PgError{Code: "57P03"}, &pgconn.PgError{Code: "57P03"}), false},
		{"connection refused", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, false},
		{"deadline", context.DeadlineExceeded, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := permanentConnectError(tc.err); got != tc.want {
				t.Fatalf("permanentConnectError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestOpenWithStartupWaitFailsAtOnceOnUnusableSettings(t *testing.T) {
	missingCA := filepath.Join(t.TempDir(), "missing.crt")
	for name, dsn := range map[string]string{
		"invalid TLS mode": "postgres://panel:private-dsn-password@127.0.0.1:1/panel?sslmode=not-a-mode",
		"missing CA file":  "postgres://panel:private-dsn-password@127.0.0.1:1/panel?sslmode=verify-full&sslrootcert=" + url.QueryEscape(missingCA),
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			store, err := OpenWithStartupWait(t.Context(), "postgres", dsn, time.Minute)
			if err == nil {
				_ = store.Close()
				t.Fatal("unusable connection settings opened a store")
			}
			if time.Since(start) > 10*time.Second {
				t.Fatalf("waited %s for settings that stay wrong", time.Since(start))
			}
			if strings.Contains(err.Error(), "private-dsn-password") {
				t.Fatalf("error contains the password: %v", err)
			}
		})
	}
}

// TestOpenWithStartupWaitReachesLateDatabase starts the way to the test
// database only after the first connection attempts have failed.
func TestOpenWithStartupWaitReachesLateDatabase(t *testing.T) {
	testDSN := os.Getenv(postgresDSNEnv)
	if testDSN == "" {
		t.Skip(postgresDSNEnv + " not set")
	}
	target, err := pgx.ParseConfig(testDSN)
	if err != nil {
		t.Fatal(err)
	}
	targetAddr := net.JoinHostPort(target.Host, strconv.Itoa(int(target.Port)))

	// Reserve a port, and free it so that nothing listens there at first.
	reserved, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lateAddr := reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	user := url.User(target.User)
	if target.Password != "" {
		user = url.UserPassword(target.User, target.Password)
	}
	lateDSN := (&url.URL{Scheme: "postgres", User: user, Host: lateAddr, Path: "/" + target.Database, RawQuery: "sslmode=disable"}).String()

	if store, err := OpenWithStartupWait(t.Context(), "postgres", lateDSN, 0); err == nil {
		_ = store.Close()
		t.Fatal("opened a database on a port where nothing listens")
	}

	const delay = 1500 * time.Millisecond
	listening := make(chan net.Listener, 1)
	timer := time.AfterFunc(delay, func() {
		listener, err := net.Listen("tcp", lateAddr)
		if err != nil {
			t.Errorf("listen on the reserved port: %v", err)
			listening <- nil
			return
		}
		listening <- listener
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go forward(client, targetAddr)
		}
	})
	t.Cleanup(func() {
		if !timer.Stop() {
			if listener := <-listening; listener != nil {
				_ = listener.Close()
			}
		}
	})

	start := time.Now()
	store, err := OpenWithStartupWait(t.Context(), "postgres", lateDSN, 30*time.Second)
	if err != nil {
		t.Fatalf("database that came up after %s was not reached: %v", delay, err)
	}
	defer func() { _ = store.Close() }()
	if waited := time.Since(start); waited < delay-100*time.Millisecond {
		t.Fatalf("opened after %s, before the database was reachable", waited)
	}
	var one int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("query through the late connection: %v (%d)", err, one)
	}
}

// forward copies one client connection to addr and back.
func forward(client net.Conn, addr string) {
	defer func() { _ = client.Close() }()
	server, err := net.Dial("tcp", addr)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	go func() {
		_, _ = io.Copy(server, client)
		_ = server.Close()
	}()
	_, _ = io.Copy(client, server)
}
