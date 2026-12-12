//go:build postgres

package db_test

import (
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func TestPostgresSFTPSessionWithLargeServiceToken(t *testing.T) {
	ctx := t.Context()
	store := db.NewPostgresTestStore(t)
	var user int64
	if err := store.DB.QueryRowContext(ctx, `INSERT INTO users(username,role) VALUES ('sftp-user','viewer') RETURNING id`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	const token int64 = 1 << 40
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO sftp_service_tokens(id,cluster,digest,prefix,created_at,seeded,registration_uid)
		VALUES (?,'local','service','prefix',?,0,'')`, token, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	sessions := auth.NewSessionStore(store)
	id, err := sessions.InsertSFTPSessionForToken(ctx, user, "local", "password", "session", 0, time.Now().Add(time.Hour), token)
	if err != nil {
		t.Fatal(err)
	}
	var got int64
	if err := store.DB.QueryRowContext(ctx, "SELECT service_token_id FROM sftp_sessions WHERE id=?", id).Scan(&got); err != nil || got != token {
		t.Fatalf("service token = %d, err = %v", got, err)
	}
}
