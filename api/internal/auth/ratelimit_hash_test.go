package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Without a PostgreSQL runtime, check() must store a fixed-size digest of the
// key, so a caller-supplied username of any length cannot grow the bucket map
// by its own size (AN-1).
func TestTokenBucket_CheckHashesKeyOnLocalPath(t *testing.T) {
	b := newTokenBucket(0, 3)
	long := strings.Repeat("u", 1<<20)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/login", nil)

	ok, err := b.check(req, long)
	if err != nil || !ok {
		t.Fatalf("check = %v, %v; want allowed", ok, err)
	}
	sum := sha256.Sum256([]byte(long))
	want := hex.EncodeToString(sum[:])
	if _, exists := b.buckets[want]; !exists {
		t.Fatalf("no bucket under the SHA-256 digest of the key; have %d entries", len(b.buckets))
	}
	for k := range b.buckets {
		if len(k) != 64 {
			t.Fatalf("stored key length = %d; want 64", len(k))
		}
	}
}

// The digest is the budget identity, so the burst still applies per username.
func TestTokenBucket_CheckBurstPerUsernameAfterHashing(t *testing.T) {
	b := newTokenBucket(0, 3)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/login", nil)
	for i := 0; i < 3; i++ {
		if ok, err := b.check(req, "alice"); err != nil || !ok {
			t.Fatalf("call %d = %v, %v; want allowed", i, ok, err)
		}
	}
	if ok, _ := b.check(req, "alice"); ok {
		t.Fatal("fourth call allowed; want the burst exhausted")
	}
	if ok, _ := b.check(req, "bob"); !ok {
		t.Fatal("other username denied; want its own bucket")
	}
}

// AllowUser drains the same bucket check consults, so a username drained
// through AllowUser is denied on the request path.
func TestTokenBucket_AllowUserSharesBucketWithCheck(t *testing.T) {
	b := newTokenBucket(0, 3)
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/login", nil)
	for i := 0; i < 3; i++ {
		if !b.AllowUser("alice") {
			t.Fatalf("AllowUser call %d denied; want allowed", i)
		}
	}
	if ok, _ := b.check(req, "alice"); ok {
		t.Fatal("check allowed a username drained through AllowUser; want denied")
	}
}
