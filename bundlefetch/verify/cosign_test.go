package verify

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
)

func TestPublisherBoundaries(t *testing.T) {
	failure := errors.New("provider unavailable")
	if got, err := keyedPublisher(nil, failure); !errors.Is(err, failure) || got != "" {
		t.Fatalf("failed key provider gave %q, %v", got, err)
	}
	if got, err := keyedPublisher(struct{}{}, nil); err == nil || got != "" {
		t.Fatalf("unsupported key gave %q, %v", got, err)
	}
	id := keylessPublisher("issuer/a", "b")
	if id == keylessPublisher("issuer/", "ab") || id == keylessPublisher("other", "b") || id != keylessPublisher("issuer/a", "b") {
		t.Fatal("publisher identity failed to distinguish an issuer or subject")
	}
}

func testPubPEM(t *testing.T) []byte {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("genkey: %v", err)
	}
	der, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

// The keyed path's transparency-log policy is a security control with no
// visible effect until a signature is actually rejected, so assert the
// CheckOpts it produces directly.
func TestNewKeyed_TransparencyLogPolicy(t *testing.T) {
	t.Run("publisher follows the verified key", func(t *testing.T) {
		key := testPubPEM(t)
		first, err := newKeyed(t.Context(), key, authn.Anonymous, false, false)
		if err != nil {
			t.Fatal(err)
		}
		same, err := newKeyed(t.Context(), key, authn.Anonymous, false, false)
		if err != nil {
			t.Fatal(err)
		}
		other, err := newKeyed(t.Context(), testPubPEM(t), authn.Anonymous, false, false)
		if err != nil {
			t.Fatal(err)
		}
		if Publisher(first) == "" || Publisher(first) != Publisher(same) || Publisher(first) == Publisher(other) || Publisher(Nop{}) != "" {
			t.Fatal("publisher did not identify the verified public key")
		}
	})
	t.Run("default verifies offline and ignores the log", func(t *testing.T) {
		v, err := newKeyed(context.Background(), testPubPEM(t), authn.Anonymous, false, false)
		if err != nil {
			t.Fatalf("newKeyed: %v", err)
		}
		co := v.(*cosignVerifier).mkOpts(context.Background())
		if !co.IgnoreTlog {
			t.Error("IgnoreTlog = false, want true: a keyed signature is complete without a log entry, and requiring one would break air-gapped clusters")
		}
		if co.RekorPubKeys != nil {
			t.Error("RekorPubKeys set, want nil when the log is not required")
		}
		if !co.Offline {
			t.Error("Offline = false, want true")
		}
		if !co.IgnoreSCT {
			t.Error("IgnoreSCT = false, want true: a keyed signature carries no Fulcio certificate")
		}
	})

	t.Run("requireTransparencyLog enforces log inclusion", func(t *testing.T) {
		// Loading the Rekor keys reaches the Sigstore TUF root, so this can
		// only run on a networked machine. Skipping keeps an offline `go test`
		// honest instead of silently asserting nothing.
		v, err := newKeyed(context.Background(), testPubPEM(t), authn.Anonymous, false, true)
		if err != nil {
			t.Skipf("rekor public keys unavailable (offline?): %v", err)
		}
		co := v.(*cosignVerifier).mkOpts(context.Background())
		if co.IgnoreTlog {
			t.Error("IgnoreTlog = true, want false when requireTransparencyLog is set")
		}
		if co.RekorPubKeys == nil {
			t.Error("RekorPubKeys = nil, want the loaded keys so inclusion proofs can be checked")
		}
		if !co.Offline {
			t.Error("Offline = false, want true: the bundled inclusion proof is checked without a live log query")
		}
	})
}

// Exercise cosign's real key loader without relying on a public TUF service.
// A bad log configuration must never downgrade a source to key-only checks.
func TestKeyedSourceRequiresConfiguredLog(t *testing.T) {
	ctx := t.Context()
	publisher := testPubPEM(t)
	path := filepath.Join(t.TempDir(), "rekor.pem")
	t.Setenv("SIGSTORE_REKOR_PUBLIC_KEY", path)
	load := func(required bool) (Verifier, error) {
		return NewKeyed(ctx, publisher, authn.Anonymous, false, required)
	}

	if got, err := load(true); !errors.Is(err, os.ErrNotExist) || got != nil {
		t.Fatalf("missing log key returned %T, %v", got, err)
	}
	offline, err := load(false)
	if err != nil || !offline.(*cosignVerifier).mkOpts(ctx).IgnoreTlog {
		t.Fatalf("explicit offline policy required a log key: %v", err)
	}
	if err := os.WriteFile(path, []byte("invalid key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := load(true); err == nil || got != nil {
		t.Fatalf("malformed log key returned %T, %v", got, err)
	}
	if err := os.WriteFile(path, testPubPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	verified, err := load(true)
	if err != nil {
		t.Fatal(err)
	}
	opts := verified.(*cosignVerifier).mkOpts(ctx)
	if opts.IgnoreTlog || !opts.Offline || opts.RekorPubKeys == nil || len(opts.RekorPubKeys.Keys) != 1 {
		t.Fatal("required inclusion proofs must use the supplied Rekor key")
	}
	if Publisher(verified) == "" || Publisher(verified) != Publisher(offline) {
		t.Fatal("the transparency log key changed the identity of the signing key")
	}
}

func TestCosignVerifier_Verify(t *testing.T) {
	v, err := newKeyed(context.Background(), testPubPEM(t), authn.Anonymous, true, false)
	if err != nil {
		t.Fatalf("newKeyed: %v", err)
	}

	t.Run("malformed digest is a parse error", func(t *testing.T) {
		if err := v.Verify(context.Background(), "registry.example/x", "not-a-digest"); err == nil {
			t.Fatal("expected a parse error for a malformed digest")
		}
	})

	t.Run("unreachable registry surfaces a verify error", func(t *testing.T) {
		// 127.0.0.1:1 is always closed → cosign's signature fetch fails
		// fast. This exercises mkOpts/baseCheckOpts and the verify-error
		// branch without reaching a real registry.
		digest := "sha256:" + strings.Repeat("a", 64)
		if err := v.Verify(context.Background(), "127.0.0.1:1/x", digest); err == nil {
			t.Fatal("expected a verify error against a closed registry")
		}
	})
}
