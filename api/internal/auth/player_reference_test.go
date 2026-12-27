package auth

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPlayerReferenceRequiresCompleteCurrentIdentity(t *testing.T) {
	ctx := t.Context()
	const user = 42
	target := [3]string{"registration-1", "namespace-1", "server-1"}
	const action, identity = "players.kick", "alias\x00current-player"
	expires := time.Now().Add(45 * time.Second).Unix()
	shared := func(key byte) context.Context {
		return context.WithValue(ctx, runtimeKey{}, &sharedAuth{deviceKey: []byte(strings.Repeat(string(key), 32))})
	}
	signed := PlayerReference(shared('a'), user, target, action, identity, expires)
	if signed == "" || strings.Contains(signed, identity) || !MatchesPlayerReference(shared('a'), user, target, action, identity, signed) {
		t.Fatal("replica did not accept a current opaque reference signed by its peer")
	}
	if MatchesPlayerReference(shared('b'), user, target, action, identity, signed) || MatchesPlayerReference(ctx, user, target, action, identity, signed) {
		t.Fatal("reference crossed signing domains")
	}
	for _, expiry := range []int64{time.Now().Unix(), time.Now().Add(2 * time.Minute).Unix()} {
		value := PlayerReference(ctx, user, target, action, identity, expiry)
		if MatchesPlayerReference(ctx, user, target, action, identity, value) {
			t.Fatalf("accepted invalid expiry %d", expiry)
		}
	}
	check := func(subject int64, ids [3]string, operation, player string) {
		t.Helper()
		if value := PlayerReference(ctx, subject, ids, operation, player, expires); value != "" || MatchesPlayerReference(ctx, subject, ids, operation, player, value) {
			t.Fatal("issued a reference for an incomplete player, principal or server")
		}
	}
	check(0, target, action, identity)
	check(user, target, "", identity)
	check(user, target, action, " ")
	check(user, target, action, string([]byte{0xff}))
	for i := range target {
		ids := target
		ids[i] = ""
		check(user, ids, action, identity)
		ids[i] = "replacement"
		if MatchesPlayerReference(shared('a'), user, ids, action, identity, signed) {
			t.Fatalf("accepted a replacement at target coordinate %d", i)
		}
	}
}
