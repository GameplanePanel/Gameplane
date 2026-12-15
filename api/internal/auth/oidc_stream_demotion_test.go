package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestFinalOIDCAdminDemotionClosesRemoteConsoleAcrossReplicas(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "oidc-stream.db")
	open := func() *db.Store {
		t.Helper()
		s, err := db.Open(t.Context(), "sqlite", dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	signInStore, streamStore := open(), open()
	if err := signInStore.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	f := newSignInFixtureWithStore(t, &ProviderPolicy{Rules: []RoleRule{{Group: "adm", Role: "admin"}}}, signInStore)
	signInStore.HelmOIDCIssuer = f.idp.issuer()
	login := f.login("adm")
	if login.Code != http.StatusFound {
		t.Fatal(login.Code, login.Body)
	}
	session := login.Result()
	defer func() { _ = session.Body.Close() }()
	var cookie *http.Cookie
	for _, c := range session.Cookies() {
		if c.Name == sessionCookie {
			cookie = c
			break
		}
	}
	if cookie == nil {
		t.Fatal("IdP callback issued no session")
	}
	if n, err := signInStore.UsablePrimaryAdminCount(t.Context(), signInStore.DB); err != nil || n != 1 {
		t.Fatalf("expected one usable primary administrator before demotion, got %d, %v", n, err)
	}
	sessions := NewSessionStore(streamStore)
	canConsole := func(u *User) bool { return u != nil && u.Can("servers:console", true, "remote", "gameplane-games") }
	check := func(ctx context.Context, id int64) bool {
		perms, err := sessions.LoadPerms(ctx, id)
		return err == nil && canConsole(&User{ID: id, Perms: perms})
	}
	stream := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !canConsole(UserFromContext(r.Context())) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()
		for {
			kind, msg, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if err := conn.Write(r.Context(), kind, msg); err != nil {
				return
			}
		}
	})
	server := httptest.NewServer(sessions.Authenticate(sessions.RevalidateStreams(func(*http.Request) bool { return true }, 250*time.Millisecond, check)(stream)))
	defer server.Close()
	url := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/servers/game/console?cluster=remote"
	opts := websocket.DialOptions{HTTPHeader: http.Header{"Cookie": {cookie.Name + "=" + cookie.Value}}}
	conn, resp, err := websocket.Dial(t.Context(), url, &opts)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.CloseNow() }()
	if err := conn.Write(t.Context(), websocket.MessageText, []byte("before")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := conn.Read(t.Context()); err != nil || string(msg) != "before" {
		t.Fatalf("remote console before demotion: %q, %v", msg, err)
	}
	f.mustLogin("unmapped")
	f.wantStored("viewer", db.RoleSourceSSO)
	if n, err := signInStore.UsablePrimaryAdminCount(t.Context(), signInStore.DB); err != nil || n != 0 {
		t.Fatalf("last primary admin: %d %v", n, err)
	}
	deadline, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := conn.Read(deadline); err == nil || deadline.Err() != nil {
		t.Fatalf("old remote stream after demotion: %v, deadline %v", err, deadline.Err())
	}
	second, resp, err := websocket.Dial(t.Context(), url, &opts)
	if second != nil {
		_ = second.CloseNow()
	}
	if resp != nil && resp.Body != nil {
		defer func() { _ = resp.Body.Close() }()
	}
	if err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("old cookie after demotion: %v, response %v", err, resp)
	}
}
