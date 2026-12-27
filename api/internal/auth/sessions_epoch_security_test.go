package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestStaleBrowserCannotIssueCredentials(t *testing.T) {
	ctx := t.Context()
	db := newAuthDB(t)
	seedUser(t, db, "alice", "pw", "viewer")
	sessions := NewSessionStore(db)
	if _, err := db.DB.ExecContext(ctx, "UPDATE users SET session_epoch=2 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	authenticated := func() context.Context {
		t.Helper()
		token, _, err := sessions.Create(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		u, _, err := sessions.lookup(ctx, token)
		if err != nil {
			t.Fatal(err)
		}
		return WithUser(ctx, u)
	}
	beforeReset := authenticated()
	if _, _, err := sessions.CreateMCPToken(beforeReset, 1, "reader", 7); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	checkRefused := func(stale context.Context) {
		t.Helper()
		if _, token, err := sessions.CreateMCPToken(stale, 1, "stale", 7); token != "" || !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("MCP issued=%t, err=%v", token != "", err)
		}
		if _, err := sessions.InsertSFTPKey(stale, 1, "stale", "sample", "fingerprint"); !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("SFTP key err=%v", err)
		}
		if err := sessions.SetSFTPPassword(stale, 1, "unusable-test-hash", 20); !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("SFTP password err=%v", err)
		}
		if err := sessions.SetSFTPLoginName(stale, 1, "stale"); !errors.Is(err, ErrCredentialSessionChanged) {
			t.Fatalf("SFTP login name err=%v", err)
		}
	}
	checkRefused(beforeReset)
	fresh := authenticated()
	if _, _, err := sessions.CreateMCPToken(fresh, 1, "reader", 7); err != nil {
		t.Fatalf("an invalidated token reserved its name: %v", err)
	}
	tokens, err := sessions.ListMCPTokens(ctx, 1)
	if err != nil || len(tokens) != 1 || tokens[0].RevokedAt != nil {
		t.Fatalf("expected one live credential, got %+v, %v", tokens, err)
	}
	checkRefused(WithMCPToken(fresh, tokens[0].ID))
	checkRefused(WithSFTPCaller(fresh, SFTPCaller{Cluster: "local", SessionID: 10}))
	if err := sessions.DeleteForUser(ctx, 1); err != nil {
		t.Fatal(err)
	}
	checkRefused(fresh)
	fresh = authenticated()
	if _, err := db.DB.ExecContext(ctx, "UPDATE users SET suspended=1 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	checkRefused(fresh)
	var stale int
	if err := db.DB.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM sftp_passwords) + (SELECT COUNT(*) FROM sftp_ssh_keys)
		+ (SELECT COUNT(*) FROM mcp_tokens WHERE name='stale')`).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("stale credential writes=%d, err=%v", stale, err)
	}
}

func TestStreamCancelsOnStalledCheck(t *testing.T) {
	ctx := t.Context()
	store := newAuthDB(t)
	seedUser(t, store, "alice", "pw", "viewer")
	sessions := NewSessionStore(store)
	token, _, err := sessions.Create(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	guard := sessions.RevalidateStreams(func(*http.Request) bool { return true }, 100*time.Millisecond, func(context.Context, int64) bool {
		close(started)
		<-release
		return true
	})
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	sessions.Authenticate(guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("stream check never started")
		}
		select {
		case <-r.Context().Done():
			w.WriteHeader(http.StatusNoContent)
		case <-time.After(3 * time.Second):
			t.Fatal("a stalled check kept the stream alive")
		}
	}))).ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		t.Errorf("stream status %d", w.Code)
	}
}

func TestBearerGuardsRefuseAnyUpgradeHeader(t *testing.T) {
	store := NewSessionStore(nil)
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	for _, tc := range []struct {
		path    string
		ctx     context.Context
		handler http.Handler
	}{
		{"/servers", WithMCPToken(t.Context(), 1), store.MCPTokenGuard(ok)},
		{"/sftp/v1/servers", WithSFTPCaller(t.Context(), SFTPCaller{Cluster: "local", SessionID: 1}), store.SFTPSessionGuard(ok)},
	} {
		for _, values := range [][]string{nil, {""}, {"", "websocket"}, {"h2c, websocket"}} {
			req := httptest.NewRequestWithContext(tc.ctx, http.MethodGet, tc.path, nil)
			for _, v := range values {
				req.Header.Add("Upgrade", v)
			}
			w := httptest.NewRecorder()
			tc.handler.ServeHTTP(w, req)
			want := http.StatusForbidden
			if values == nil {
				want = http.StatusNoContent
			}
			if w.Code != want {
				t.Errorf("%s upgrade %q got %d want %d", tc.path, values, w.Code, want)
			}
		}
	}
}

func TestStreamOpeningRechecksBrowserAndBearerCredentials(t *testing.T) {
	store := newAuthDB(t)
	seedUser(t, store, "alice", "pw", "viewer")
	sessions := NewSessionStore(store)
	ctx := t.Context()
	for _, source := range []string{"browser", "mcp", "sftp"} {
		t.Run(source, func(t *testing.T) {
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/servers", nil)
			var revoke func() error
			switch source {
			case "browser":
				token, _, err := sessions.Create(ctx, 1)
				if err != nil {
					t.Fatal(err)
				}
				req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
				revoke = func() error { return sessions.DeleteForUser(ctx, 1) }
			case "mcp":
				tok, raw, err := sessions.CreateMCPToken(ctx, 1, "stream", 7)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+raw)
				revoke = func() error { return sessions.RevokeMCPToken(ctx, 1, tok.ID) }
			case "sftp":
				token, _, err := sessions.IssueSFTPSession(ctx, 1, "local", "password", 0)
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				revoke = func() error { return sessions.RevokeSFTPSessionToken(ctx, token) }
			}
			check := sessions.RevalidateStreams(func(*http.Request) bool { return true }, time.Minute, func(context.Context, int64) bool { return true })
			w := httptest.NewRecorder()
			sessions.Authenticate(check(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !RevalidateStreamSession(r.Context()) {
					t.Fatal("live credential refused")
				}
				if err := revoke(); err != nil {
					t.Fatal(err)
				}
				if RevalidateStreamSession(r.Context()) {
					t.Fatal("revoked credential allowed to open a stream")
				}
				w.WriteHeader(http.StatusNoContent)
			}))).ServeHTTP(w, req)
			if w.Code != http.StatusNoContent {
				t.Fatalf("handler status %d", w.Code)
			}
		})
	}
}

// A session created at an older epoch is refused once the account's
// session_epoch moves on, even though its row still exists. This is the
// race a password reset closes: a login that verified the old password
// while the reset ran writes its session at the old epoch.
func TestSessions_LookupRejectsStaleEpoch(t *testing.T) {
	s := newAuthDB(t)
	seedUser(t, s, "alice", "pw", "admin")
	store := NewSessionStore(s)

	tok, _, err := store.createAtEpoch(t.Context(), 1, 0)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, _, err := store.lookup(t.Context(), tok); err != nil {
		t.Fatalf("session at the current epoch refused: %v", err)
	}
	if _, err := s.DB.ExecContext(t.Context(),
		`UPDATE users SET session_epoch = session_epoch + 1 WHERE id = ?`, 1); err != nil {
		t.Fatalf("bump epoch: %v", err)
	}
	if _, _, err := store.lookup(t.Context(), tok); err == nil {
		t.Fatal("session at a stale epoch still accepted")
	}
}

func TestBrowserSignInSurvivesSessionRemoval(t *testing.T) {
	ctx := t.Context()
	s := newAuthDB(t)
	seedUser(t, s, "alice", "pw", "viewer")
	sessions := NewSessionStore(s)
	if _, _, err := sessions.createAtEpoch(ctx, 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := sessions.DeleteForUser(ctx, 1); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := s.DB.QueryRowContext(ctx, `SELECT last_sign_in_at FROM users WHERE id=1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339, db.NormalizeTimestamp(raw)); err != nil {
		t.Fatalf("unparseable sign-in date %q: %v", raw, err)
	}
}

func TestSignInRefusesAccountChangedAfterVerification(t *testing.T) {
	store := newAuthDB(t)
	seedUser(t, store, "late-reset", "pw", "viewer")
	sessions := NewSessionStore(store)
	for _, q := range []string{
		"UPDATE users SET suspended=1 WHERE id=1",
		"UPDATE users SET suspended=0, session_epoch=1 WHERE id=1",
	} {
		if _, err := store.DB.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
		token, csrf, err := sessions.createAtEpoch(t.Context(), 1, 0)
		if !errors.Is(err, errSessionInvalid) || token != "" || csrf != "" {
			t.Fatalf("stale sign-in issued a cookie or wrong error %v", err)
		}
	}
	var rows int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sessions").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("invalid sign-in left %d sessions: %v", rows, err)
	}
}
