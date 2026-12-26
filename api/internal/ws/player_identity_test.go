package ws

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

func TestGameBindingRejectsRevokedCredentialWithUnchangedGrants(t *testing.T) {
	ctx, store, _, reg := newGameRouteFixture(t, map[string]any{"rcon": map[string]any{"protocol": "source"}}, `[{"action":"server.view"},{"action":"players.count"}]`)
	rt := &access.Runtime{Registry: reg, Store: store}
	ctx = access.WithRuntime(ctx, rt)
	srv, err := rt.Resolve(ctx, "local", scope.DefaultNamespace, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	snap, err := access.Load(ctx, store, 42, srv.Target)
	if err != nil {
		t.Fatal(err)
	}
	previous := access.Binding{Server: srv, Snapshot: snap}
	if _, ok := refreshGameBinding(ctx, previous, "players.count"); !ok {
		t.Fatal("current credential was rejected")
	}
	if _, err := store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=42"); err != nil {
		t.Fatal(err)
	}
	current, err := access.Load(ctx, store, 42, srv.Target)
	if err != nil || !snap.SameAuthority(current) {
		t.Fatalf("expected only the credential to change: %v", err)
	}
	for _, effect := range []string{"players.count", "players.roster", "players.kick", "players.ban", "players.unban", ""} {
		if _, ok := refreshGameBinding(ctx, previous, effect); ok {
			t.Errorf("accepted a revoked session while refreshing %q", effect)
		}
	}
}
