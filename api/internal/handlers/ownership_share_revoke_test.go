package handlers

import (
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/scope"
)

// A transfer to another owner revokes the server's active share links, so the
// previous owner's links stop resolving.
func TestOwnership_TransferRevokesShareLinks(t *testing.T) {
	owner := ownerOnlyTestOwnerID
	server := newShareTestServer("alpha", owner)
	testObjectIdentity(server)
	r, store := ownerOperationRoutes(t, clusterTestRegistry(shareTestClient(server)))
	uid := seedUser(t, store, "bob", "viewer", "recipient-password")

	raw, _, err := store.CreateShareLink(t.Context(), scope.DefaultCluster, "gameplane-games", "alpha", owner, true, nil)
	if err != nil {
		t.Fatalf("create share link: %v", err)
	}
	if _, err := store.LookupShareLink(t.Context(), raw); err != nil {
		t.Fatalf("link should resolve before the transfer: %v", err)
	}

	rr := doWithUser(t, r, "POST", "/servers/alpha:transfer", map[string]any{"userId": uid}, testAdminUser())
	if rr.Code != 204 {
		t.Fatalf("transfer: got %d %s", rr.Code, rr.Body)
	}
	if _, err := store.LookupShareLink(t.Context(), raw); err == nil {
		t.Fatal("link still resolves after the server changed owner")
	}
}
