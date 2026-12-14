package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// Report GP-02 (2026-11-30): on SQLite, a browser WebSocket opened before
// logout kept delivering data afterwards, because only PostgreSQL panels
// re-checked browser streams. These tests drive the middleware chain main.go
// builds (session, RBAC, revalidateStreams) with a real WebSocket on each
// database driver.

const (
	streamTestInterval = 200 * time.Millisecond
	// Each re-check must finish within one interval or the stream is closed.
	// With many sockets on SQLite's single connection under the race detector,
	// the load test leaves a wide margin.
	streamLoadTestInterval = time.Second
)

// streamTestServers answers for one server in the "remote" cluster, like the
// registry does for the RBAC middleware and the stream grant re-check.
type streamTestServers struct {
	current atomic.Pointer[unstructured.Unstructured]
}

func (f *streamTestServers) GetServer(_ context.Context, cluster, ns, name string) (*unstructured.Unstructured, error) {
	if obj := f.current.Load(); obj != nil && cluster == "remote" && ns == scope.DefaultNamespace && name == obj.GetName() {
		return obj, nil
	}
	return nil, errors.New("server unavailable")
}

func (*streamTestServers) IDs() []string { return []string{scope.DefaultCluster, "remote"} }

func (*streamTestServers) ResolveWorkloadScope(_ context.Context, cl, ns string) (scope.WorkloadIdentity, error) {
	if cl == "remote" && ns == "*" {
		return scope.WorkloadIdentity{Cluster: cl, Namespace: ns, RegistrationUID: "registered"}, nil
	}
	return scope.WorkloadIdentity{}, errors.New("unknown test scope")
}

// streamTestPanel is one API process: the protected middleware chain in front
// of a console socket that records every message it is sent.
type streamTestPanel struct {
	url      string
	sessions *auth.SessionStore
	servers  *streamTestServers
	received chan string
	closed   chan struct{}
}

func newStreamTestPanel(t *testing.T, store *db.Store, interval time.Duration, sockets int) *streamTestPanel {
	t.Helper()
	p := &streamTestPanel{
		sessions: auth.NewSessionStore(store),
		servers:  &streamTestServers{},
		received: make(chan string, 16),
		closed:   make(chan struct{}, sockets),
	}
	p.sessions.SetWorkloadPolicy(p.servers, rbac.WorkloadPermissionAllowed)
	game := &unstructured.Unstructured{}
	game.SetName("game")
	game.SetNamespace(scope.DefaultNamespace)
	game.SetUID("original")
	game.SetAnnotations(map[string]string{"gameplane.local/owner-id": "42"})
	p.servers.current.Store(game)

	console := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { p.closed <- struct{}{} }()
		defer func() { _ = conn.CloseNow() }()
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			p.received <- string(data)
		}
	})
	mux := http.NewServeMux()
	mux.Handle("GET /ws/servers/game/console", p.sessions.Authenticate(
		rbac.Middleware(p.servers)(revalidateStreams(p.sessions, p.servers, interval)(console))))
	mux.Handle("POST /auth/logout", p.sessions.Authenticate(p.sessions.HandleLogout()))
	mux.Handle("GET /users/me", p.sessions.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	p.url = server.URL
	return p
}

func (p *streamTestPanel) call(t *testing.T, method, path, session, csrf string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, p.url+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "gameplane_session", Value: session})
	req.Header.Set("X-Gameplane-CSRF", csrf)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// A reverse proxy may combine tokens on one line or send repeated Upgrade
// headers. Exercise the handshake parser and stream middleware together.
type repeatedUpgradeTransport struct{}

func (repeatedUpgradeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header["Upgrade"] = []string{"h2c", "other, WebSocket"}
	return http.DefaultTransport.RoundTrip(out)
}

// openConsole opens the console socket and returns it with a context that is
// done once the server has closed it.
func (p *streamTestPanel) openConsole(t *testing.T, session string) (*websocket.Conn, context.Context) {
	t.Helper()
	return p.dialConsole(t, session, nil)
}

func (p *streamTestPanel) dialConsole(t *testing.T, session string, client *http.Client) (*websocket.Conn, context.Context) {
	t.Helper()
	header := http.Header{}
	header.Set("Cookie", (&http.Cookie{Name: "gameplane_session", Value: session}).String())
	conn, resp, err := websocket.Dial(t.Context(), strings.Replace(p.url, "http://", "ws://", 1)+"/ws/servers/game/console?cluster=remote",
		&websocket.DialOptions{HTTPHeader: header, HTTPClient: client})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("open console: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn, conn.CloseRead(t.Context())
}

func streamTestExec(t *testing.T, store *db.Store, query string, args ...any) {
	t.Helper()
	if _, err := store.DB.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// runStreamRevocation opens a console as user 42 on streamStore, removes its
// authorization through revokeStore (the same database, possibly another
// replica's pool) and expects the socket to close and to deliver no more input.
func runStreamRevocation(t *testing.T, streamStore, revokeStore *db.Store) {
	streamTestExec(t, revokeStore, `INSERT INTO users(id,username,display_name,email) VALUES (42,'player','','')`)
	cases := []struct {
		name string
		// roleGrant opens the console through a namespace-wide role instead of
		// the ownership grant on the server.
		roleGrant       bool
		repeatedUpgrade bool
		revoke          func(t *testing.T, p *streamTestPanel, session, csrf string)
	}{
		{name: "logout", revoke: func(t *testing.T, p *streamTestPanel, session, csrf string) {
			if got := p.call(t, http.MethodPost, "/auth/logout", session, csrf); got != http.StatusNoContent {
				t.Fatalf("logout status = %d, want 204", got)
			}
		}},
		{name: "session expired", revoke: func(t *testing.T, _ *streamTestPanel, _, _ string) {
			streamTestExec(t, revokeStore, `UPDATE sessions SET expires_at = ? WHERE user_id = 42`,
				time.Now().Add(-time.Minute).UTC().Format(time.RFC3339))
		}},
		{name: "repeated upgrade headers", repeatedUpgrade: true, revoke: func(t *testing.T, _ *streamTestPanel, _, _ string) {
			streamTestExec(t, revokeStore, "DELETE FROM sessions WHERE user_id=42")
		}},
		{name: "password reset", revoke: func(t *testing.T, _ *streamTestPanel, _, _ string) {
			streamTestExec(t, revokeStore, `UPDATE users SET session_epoch = session_epoch + 1 WHERE id = 42`)
		}},
		{name: "ownership removed", revoke: func(_ *testing.T, p *streamTestPanel, _, _ string) {
			next := p.servers.current.Load().DeepCopy()
			next.SetAnnotations(nil)
			p.servers.current.Store(next)
		}},
		{name: "role removed", roleGrant: true, revoke: func(t *testing.T, _ *streamTestPanel, _, _ string) {
			streamTestExec(t, revokeStore, `DELETE FROM user_role_bindings WHERE user_id = 42`)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := newStreamTestPanel(t, streamStore, streamTestInterval, 1)
			streamTestExec(t, revokeStore, `DELETE FROM user_role_bindings WHERE user_id = 42`)
			if tc.roleGrant {
				// The role is the only grant for a non-owner.
				plain := p.servers.current.Load().DeepCopy()
				plain.SetAnnotations(nil)
				p.servers.current.Store(plain)
				streamTestExec(t, revokeStore, "INSERT INTO roles(name) VALUES ('stream-operator')")
				streamTestExec(t, revokeStore, "INSERT INTO role_permissions(role_name,permission) VALUES ('stream-operator','servers:console')")
				streamTestExec(t, revokeStore, "INSERT INTO user_role_bindings(user_id,role_name,cluster,namespace,registration_uid,binding_kind) VALUES (42,'stream-operator','remote','*','registered','workload')")
			}
			session, csrf, err := p.sessions.Create(t.Context(), 42)
			if err != nil {
				t.Fatal(err)
			}
			var client *http.Client
			if tc.repeatedUpgrade {
				client = &http.Client{Transport: repeatedUpgradeTransport{}}
			}
			conn, open := p.dialConsole(t, session, client)

			// Several re-checks pass while the user is still authorized.
			select {
			case <-open.Done():
				t.Fatal("console closed while the user was still authorized")
			case <-time.After(3 * streamTestInterval):
			}
			if err := conn.Write(t.Context(), websocket.MessageText, []byte("before")); err != nil {
				t.Fatalf("console unusable while authorized: %v", err)
			}
			select {
			case got := <-p.received:
				if got != "before" {
					t.Fatalf("console received %q, want %q", got, "before")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("console input was not delivered while authorized")
			}

			tc.revoke(t, p, session, csrf)

			select {
			case <-open.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("console stayed open after its authorization was removed")
			}
			select {
			case <-p.closed:
			case <-time.After(5 * time.Second):
				t.Fatal("console handler kept running after its authorization was removed")
			}
			// The handler has returned, so nothing sent from now on can reach
			// the console; the client's write fails on the closed socket.
			if err := conn.Write(t.Context(), websocket.MessageText, []byte("after")); err == nil {
				t.Fatal("write on the closed console succeeded")
			}
			if tc.name == "logout" {
				if got := p.call(t, http.MethodGet, "/users/me", session, csrf); got != http.StatusUnauthorized {
					t.Fatalf("request with the logged-out session = %d, want 401", got)
				}
			}
		})
	}
}

// runStreamRevocationUnderLoad keeps many consoles open at once, so their
// re-checks compete for the database (a single connection on SQLite). None may
// be closed while the session is valid, and logout must close every one.
func runStreamRevocationUnderLoad(t *testing.T, streamStore, revokeStore *db.Store) {
	const sockets = 16
	streamTestExec(t, revokeStore, `INSERT INTO users(id,username,display_name,email) VALUES (42,'player','','')`)
	p := newStreamTestPanel(t, streamStore, streamLoadTestInterval, sockets)
	session, csrf, err := p.sessions.Create(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	open := make([]context.Context, 0, sockets)
	for range sockets {
		_, ctx := p.openConsole(t, session)
		open = append(open, ctx)
	}
	time.Sleep(3 * streamLoadTestInterval)
	for i, ctx := range open {
		if ctx.Err() != nil {
			t.Fatalf("console %d closed while the session was valid", i)
		}
	}
	if got := p.call(t, http.MethodPost, "/auth/logout", session, csrf); got != http.StatusNoContent {
		t.Fatalf("logout status = %d, want 204", got)
	}
	for i, ctx := range open {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("console %d stayed open after logout", i)
		}
	}
}

// sqliteStreamStore opens a file-backed SQLite database the way the API does:
// one connection, WAL and the busy timeout.
func sqliteStreamStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(t.Context(), "sqlite", filepath.Join(t.TempDir(), "panel.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return store
}

func TestStreamRevocationSQLite(t *testing.T) {
	store := sqliteStreamStore(t)
	runStreamRevocation(t, store, store)
}

func TestStreamRevocationUnderLoadSQLite(t *testing.T) {
	store := sqliteStreamStore(t)
	runStreamRevocationUnderLoad(t, store, store)
}
