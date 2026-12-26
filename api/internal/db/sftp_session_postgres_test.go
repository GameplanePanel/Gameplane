//go:build postgres

package db_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/handlers"
)

func TestPostgresSFTPSessionWithLargeServiceToken(t *testing.T) {
	ctx := t.Context()
	store := db.NewPostgresTestStore(t)
	var user int64
	if err := store.DB.QueryRowContext(ctx, `INSERT INTO users(username,role) VALUES ('sftp-user','viewer') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	const token int64 = 1 << 40
	service := auth.SFTPServicePrefix + strings.Repeat("A", 43)
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,seeded,registration_uid)
		VALUES (?,'local',?,'prefix',?,0,'')`, token, auth.SFTPTokenDigest(service), time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	live := auth.SFTPSessionTokenPrefix + strings.Repeat("A", 43)
	firstExpiry := time.Now().Add(time.Minute)
	id, err := sessions.InsertSFTPSessionForToken(ctx, user, "local", "password", auth.SFTPTokenDigest(live), 0, firstExpiry, token)
	if err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := store.DB.QueryRowContext(ctx, "SELECT service_token_id FROM sftp_sessions WHERE id=?", id).Scan(&got); err != nil || got != token {
		t.Fatalf("service token = %d, err = %v", got, err)
	}

	// Run the same maximum batch through service authentication, the locked
	// service recheck and PostgreSQL parameter rebinding on both endpoints.
	foreign, _, err := sessions.IssueSFTPSession(ctx, user, "remote", "password", 0)
	if err != nil {
		t.Fatal(err)
	}
	tokens := make([]string, auth.SFTPMaxEndDigests)
	tokens[0], tokens[1] = live, foreign
	for i := 2; i < len(tokens); i++ {
		tokens[i] = auth.SFTPSessionTokenPrefix + strconv.Itoa(i)
	}
	body, err := json.Marshal(map[string][]string{"sessionTokens": tokens})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	handlers.MountSFTPLogin(router, sessions, store, nil, nil)
	post := func(route string, want int) []byte {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/sftp/v1/sessions/"+route, bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+service)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s status %d, want %d", route, rec.Code, want)
		}
		return rec.Body.Bytes()
	}
	var check struct{ Revoked []string }
	if err := json.Unmarshal(post("check", http.StatusOK), &check); err != nil || !slices.Equal(check.Revoked, tokens[1:]) {
		t.Fatalf("maximum batch reported %d invalid tokens: %v", len(check.Revoked), err)
	}
	if _, current, err := sessions.LookupSFTPSessionToken(ctx, live); err != nil || !current.ExpiresAt.After(firstExpiry) {
		t.Fatalf("live session failed to renew: %v", err)
	}
	post("end", http.StatusNoContent)
	if _, _, err := sessions.LookupSFTPSessionToken(ctx, live); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("ended session still active: %v", err)
	}
	if _, _, err := sessions.LookupSFTPSessionToken(ctx, foreign); err != nil {
		t.Fatalf("foreign session changed: %v", err)
	}
	if err := sessions.RevokeSFTPServiceToken(ctx, "local", token); err != nil {
		t.Fatal(err)
	}
	post("check", http.StatusUnauthorized)
}

func TestPostgresSFTPSeedRotation(t *testing.T) {
	store := db.NewPostgresTestStore(t)
	ctx := t.Context()
	const cluster = "local"
	old := auth.SFTPServicePrefix + strings.Repeat("B", 43)
	current := auth.SFTPServicePrefix + strings.Repeat("C", 43)
	s := auth.NewSessionStore(store)
	if err := s.SeedSFTPServiceToken(ctx, cluster, old); err != nil {
		t.Fatal(err)
	}
	// All replicas see the same replacement Secret during the rollout.
	const replicas = 4
	results := make(chan error, replicas)
	start := make(chan struct{})
	for range replicas {
		go func() {
			<-start
			results <- auth.NewSessionStore(store).SeedSFTPServiceToken(ctx, cluster, current)
		}()
	}
	close(start)
	for range replicas {
		if err := <-results; err != nil {
			t.Errorf("seed from replica: %v", err)
		}
	}
	if _, err := store.DB.ExecContext(ctx, `UPDATE sftp_service_tokens SET revoked_at='2000-01-01T00:00:00Z'
		WHERE revoked_at IS NOT NULL`); err != nil {
		t.Fatal(err)
	}
	if err := s.SeedSFTPServiceToken(ctx, cluster, old); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AuthenticateSFTPService(ctx, old); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("retired seed after rollback: %v", err)
	}
	id, _, err := s.AuthenticateSFTPService(ctx, current)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListSFTPServiceTokens(ctx, cluster); err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("rotated token list: %d rows, %v", len(rows), err)
	}
}
