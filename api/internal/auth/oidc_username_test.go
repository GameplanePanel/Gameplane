package auth

import "testing"

// Subjects that share a long prefix must still each get a free username when the preferred name is taken.
func TestCreateLinkedUserGivesDistinctNamesToSharedPrefixSubjects(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	seen := map[string]bool{}
	for _, sub := range []string{"auth0|65aaa", "auth0|65bbb", "auth0|65ccc"} {
		tx, err := store.DB.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		u, err := createLinkedUser(ctx, tx, "https://idp", oidcProfile{Sub: sub, PreferredUsername: "alice"}, "viewer")
		if err != nil {
			_ = tx.Rollback()
			t.Fatalf("%s: %v", sub, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if seen[u.Username] {
			t.Fatalf("%s got username %q already in use", sub, u.Username)
		}
		seen[u.Username] = true
	}
	if len(seen) != 3 {
		t.Fatalf("usernames %v, want three distinct", seen)
	}
}
