package handlers

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// sftpEndRevokedAt returns the revoked_at column of the session behind raw.
func sftpEndRevokedAt(t *testing.T, env sftpLoginEnv, raw string) sql.NullString {
	t.Helper()
	var v sql.NullString
	if err := env.store.DB.QueryRowContext(t.Context(),
		`SELECT revoked_at FROM sftp_sessions WHERE digest = ?`, auth.SFTPTokenDigest(raw)).Scan(&v); err != nil {
		t.Fatalf("read session: %v", err)
	}
	return v
}

func sftpEndBody(t *testing.T, tokens []string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"sessionTokens": tokens})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func TestSFTPEndUnit_RevokesOwnClusterAndIgnoresForeign(t *testing.T) {
	env := newSFTPLoginEnv(t)
	_, uid := env.seedUser(t, "x")
	own, _, err := env.sessions.IssueSFTPSession(t.Context(), uid, scope.DefaultCluster, "password", 0)
	if err != nil {
		t.Fatalf("issue own: %v", err)
	}
	foreign, _, err := env.sessions.IssueSFTPSession(t.Context(), uid, "other-cluster", "password", 0)
	if err != nil {
		t.Fatalf("issue foreign: %v", err)
	}
	h := sftpLoginRouter(env)
	body := sftpEndBody(t, []string{own, foreign, "plain-token", auth.SFTPSessionTokenPrefix + "unknown", own})
	rr := sftpUnitRawPost(t, env, h, "/sftp/v1/sessions/end", body)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
	if !sftpEndRevokedAt(t, env, own).Valid {
		t.Fatal("own-cluster session was not revoked")
	}
	if sftpEndRevokedAt(t, env, foreign).Valid {
		t.Fatal("foreign-cluster session must stay live")
	}
}

func TestSFTPEndUnit_EmptyListIsNoContent(t *testing.T) {
	env := newSFTPLoginEnv(t)
	rr := sftpUnitRawPost(t, env, sftpLoginRouter(env), "/sftp/v1/sessions/end", `{"sessionTokens":[]}`)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPEndUnit_InvalidJSON(t *testing.T) {
	env := newSFTPLoginEnv(t)
	rr := sftpUnitRawPost(t, env, sftpLoginRouter(env), "/sftp/v1/sessions/end", "{not json")
	if rr.Code != http.StatusBadRequest || sftpProblemID(t, rr) != "server.common.invalid_json" {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPEndUnit_RejectsMissingOrBadServiceToken(t *testing.T) {
	env := newSFTPLoginEnv(t)
	h := sftpLoginRouter(env)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/sftp/v1/sessions/end", strings.NewReader(`{"sessionTokens":[]}`))
	req.Header.Set("Accept", "application/problem+json")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status %d body %s", rr.Code, rr.Body.String())
	}

	// Called without the service-auth middleware there is no caller in the context.
	lh := &sftpLoginHandler{sessions: env.sessions, store: env.store, files: env.files, aud: env.aud}
	req = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/x", strings.NewReader("{}"))
	req.Header.Set("Accept", "application/problem+json")
	rr = httptest.NewRecorder()
	lh.end(rr, req)
	if rr.Code != http.StatusUnauthorized || sftpProblemID(t, rr) != "server.common.unauthenticated" {
		t.Fatalf("no caller: status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPEndUnit_OversizeList(t *testing.T) {
	env := newSFTPLoginEnv(t)
	tokens := make([]string, sftpCheckMaxTokens+1)
	for i := range tokens {
		tokens[i] = auth.SFTPSessionTokenPrefix + "x"
	}
	rr := sftpUnitRawPost(t, env, sftpLoginRouter(env), "/sftp/v1/sessions/end", sftpEndBody(t, tokens))
	if rr.Code != http.StatusBadRequest || sftpProblemID(t, rr) != "server.bad_request" {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPEndUnit_StoreFailure(t *testing.T) {
	env := newSFTPLoginEnv(t)
	deadStore := newTestStore(t)
	deadSessions := auth.NewSessionStore(deadStore)
	if err := deadStore.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	h := &sftpLoginHandler{sessions: deadSessions, store: deadStore, files: env.files, aud: env.aud}
	req := httptest.NewRequestWithContext(auth.WithSFTPCaller(t.Context(), auth.SFTPCaller{Cluster: scope.DefaultCluster}),
		http.MethodPost, "/sftp/v1/sessions/end", strings.NewReader(sftpEndBody(t, []string{auth.SFTPSessionTokenPrefix + "abc"})))
	req.Header.Set("Accept", "application/problem+json")
	rr := httptest.NewRecorder()
	h.end(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d body %s", rr.Code, rr.Body.String())
	}
}

func TestSFTPEndUnit_StoreRejectsOversizeDirectly(t *testing.T) {
	env := newSFTPLoginEnv(t)
	digests := make([]string, auth.SFTPMaxEndDigests+1)
	if err := env.sessions.EndSFTPSessions(t.Context(), scope.DefaultCluster, digests); err == nil {
		t.Fatal("expected an error for an oversize digest list")
	}
}

func TestSFTPServiceRequestHasOneUnambiguousBody(t *testing.T) {
	env := newSFTPLoginEnv(t)
	h := sftpLoginRouter(env)
	_, id := env.seedUser(t, "x")
	live := env.serverToken(t, id)
	for _, tc := range []struct{ path, body string }{
		{"login", `{"username":"one","userName":"two","password":"x","remoteAddr":"192.0.2.1:4022"}`},
		{"login", `{"username":"one","password":"x","unexpected":true}`},
		{"login", `null`},
		{"login", `{"username":"one","password":"x","publicKey":null}`},
		{"login", `{"username":"one","password":null,"publicKey":"key"}`},
		{"login", `{"username":"one","password":"x","remoteAddr":null}`},
		{"sessions/check", `{"sessionTokens":[],"SessionTokens":[]}`},
		{"sessions/check", `{"sessionTokens":[],"cluster":"other"}`},
		{"sessions/check", `{}`},
		{"sessions/check", `{"sessionTokens":[null]}`},
		{"sessions/end", `{"sessionTokens":[]} {}`},
		{"sessions/end", `{"sessionTokens":null}`},
		{"sessions/end", `{"sessionTokens":["` + live + `",null]}`},
		{"sessions/end", `{"sessionTokens":[]}` + strings.Repeat(" ", 1<<20)},
	} {
		if rr := sftpUnitRawPost(t, env, h, "/sftp/v1/"+tc.path, tc.body); rr.Code != 400 || sftpProblemID(t, rr) != "server.common.invalid_json" {
			t.Fatalf("%s accepted ambiguous service request: %d", tc.path, rr.Code)
		}
	}
	if sftpEndRevokedAt(t, env, live).Valid {
		t.Fatal("invalid batch revoked its valid token")
	}
}

func TestSFTPSessionBatchesRecheckIssuingService(t *testing.T) {
	for _, route := range []string{"check", "end"} {
		t.Run(route, func(t *testing.T) {
			env := newSFTPLoginEnv(t)
			ctx := t.Context()
			_, uid := env.seedUser(t, "x")
			other, raw, err := env.sessions.CreateSFTPServiceToken(ctx, scope.DefaultCluster)
			if err != nil {
				t.Fatal(err)
			}
			token, _, err := env.sessions.IssueSFTPSessionForToken(ctx, uid, scope.DefaultCluster, "password", 0, other.ID)
			if err != nil {
				t.Fatal(err)
			}
			nearExpiry := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
			if _, err := env.store.DB.ExecContext(ctx, `UPDATE sftp_sessions SET expires_at=? WHERE digest=?`, nearExpiry, auth.SFTPTokenDigest(token)); err != nil {
				t.Fatal(err)
			}
			h := sftpLoginRouter(env)
			path := "/sftp/v1/sessions/" + route
			payload := sftpEndBody(t, []string{token})
			// The first service is revoked after middleware admission. The
			// other service's login must remain untouched by that request.
			body := &ownerRequestReader{reader: strings.NewReader(payload), before: func() {
				if err := env.sessions.RevokeSFTPServiceToken(ctx, scope.DefaultCluster, env.svcID); err != nil {
					t.Fatal(err)
				}
			}}
			req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, body)
			req.Header.Set("Authorization", "Bearer "+env.svcRaw)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if body.before != nil || rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), token) {
				t.Fatalf("stale endpoint status %d after admission=%v", rec.Code, body.before == nil)
			}
			var expires string
			if err := env.store.DB.QueryRowContext(ctx, `SELECT expires_at FROM sftp_sessions WHERE digest=? AND revoked_at IS NULL`, auth.SFTPTokenDigest(token)).Scan(&expires); err != nil || expires != nearExpiry {
				t.Fatalf("stale endpoint changed an active login: %v", err)
			}
			env.svcRaw = raw
			if route == "end" {
				if rr := sftpUnitRawPost(t, env, h, path, payload); rr.Code != 204 || !sftpEndRevokedAt(t, env, token).Valid {
					t.Fatalf("end via active token: %d", rr.Code)
				}
				return
			}
			tokens := make([]string, sftpCheckMaxTokens)
			tokens[0] = token
			for i := 1; i < len(tokens); i++ {
				tokens[i] = auth.SFTPSessionTokenPrefix + strconv.Itoa(i)
			}
			rr := sftpUnitRawPost(t, env, h, path, sftpEndBody(t, tokens))
			var checked struct{ Revoked []string }
			if err := json.Unmarshal(rr.Body.Bytes(), &checked); rr.Code != 200 || rr.Header().Get("Cache-Control") != "no-store" || err != nil || !slices.Equal(checked.Revoked, tokens[1:]) {
				t.Fatalf("check maximum batch: %d %v", rr.Code, err)
			}
		})
	}
}
