package main

import (
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
)

// The chart's SFTP token must be enrolled once a slot frees up, not cached as seeded while it was refused.
func TestSeedSFTPServiceTokenRetriesAfterASlotIsFreed(t *testing.T) {
	ctx := t.Context()
	sessions := auth.NewSessionStore(sqliteStreamStore(t))
	seed := auth.SFTPServicePrefix + strings.Repeat("A", 43)
	seedFn := seedSFTPServiceToken(sessions)

	var last auth.SFTPServiceToken
	for range auth.SFTPMaxActiveServiceTokens {
		tok, _, err := sessions.CreateSFTPServiceToken(ctx, "local")
		if err != nil {
			t.Fatal(err)
		}
		last = tok
	}
	if err := seedFn(ctx, seed); err == nil {
		t.Fatal("seed at the active token limit reported success")
	}
	if err := sessions.RevokeSFTPServiceToken(ctx, "local", last.ID); err != nil {
		t.Fatal(err)
	}
	if err := seedFn(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessions.AuthenticateSFTPService(ctx, seed); err != nil {
		t.Fatalf("seeded token not active: %v", err)
	}
}
