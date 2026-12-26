package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func settingsRevisionTestContext(ctx context.Context, key []byte) context.Context {
	return context.WithValue(ctx, runtimeKey{}, &sharedAuth{deviceKey: key})
}

func TestSettingsRevisionRoundTrip(t *testing.T) {
	local := t.Context()
	first := settingsRevisionTestContext(local, bytes.Repeat([]byte{1}, 32))
	second := settingsRevisionTestContext(local, bytes.Repeat([]byte{1}, 32))
	binding := []byte("server-uid/account-42")
	when := time.Date(2026, time.January, 3, 12, 34, 56, 123456789, time.FixedZone("fixture", -7*60*60))
	for _, tc := range []struct {
		name       string
		seal, open context.Context
	}{
		{"local", local, local},
		{"shared", first, second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, heartbeat := range []time.Time{{}, when} {
				token := SealSettingsRevision(tc.seal, binding, heartbeat)
				if token == "" || len(token) > 128 {
					t.Fatalf("unexpected revision length %d", len(token))
				}
				if token == SealSettingsRevision(tc.seal, binding, heartbeat) {
					t.Fatal("repeated seals produced identical revisions")
				}
				got, ok := OpenSettingsRevision(tc.open, binding, token)
				if !ok || got != heartbeat.UTC() {
					t.Fatalf("opened heartbeat = %v, %v, want %v", got, ok, heartbeat.UTC())
				}
			}
		})
	}
}

func TestSettingsRevisionRequiresKeyAndBinding(t *testing.T) {
	ctx := settingsRevisionTestContext(t.Context(), bytes.Repeat([]byte{1}, 32))
	binding := []byte("server-uid/account-42")
	heartbeat := time.Unix(123, 456)
	token := SealSettingsRevision(ctx, binding, heartbeat)
	if token == "" {
		t.Fatal("missing reference revision")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		binding []byte
		canSeal bool
	}{
		{"other account", ctx, []byte("server-uid/account-43"), true},
		{"other server", ctx, []byte("other-uid/account-42"), true},
		{"other key", settingsRevisionTestContext(ctx, bytes.Repeat([]byte{2}, 32)), binding, true},
		{"missing binding", ctx, nil, false},
		{"missing key", settingsRevisionTestContext(ctx, nil), binding, false},
		{"short key", settingsRevisionTestContext(ctx, bytes.Repeat([]byte{1}, 31)), binding, false},
		{"long key", settingsRevisionTestContext(ctx, bytes.Repeat([]byte{1}, 33)), binding, false},
		{"canceled", canceled, binding, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SealSettingsRevision(tc.ctx, tc.binding, heartbeat) != ""; got != tc.canSeal {
				t.Fatalf("sealed = %v, want %v", got, tc.canSeal)
			}
			if got, ok := OpenSettingsRevision(tc.ctx, tc.binding, token); ok || !got.IsZero() {
				t.Fatal("opened a revision outside its original context")
			}
		})
	}
}

func TestSettingsRevisionRejectsInvalidTokens(t *testing.T) {
	ctx := t.Context()
	binding := []byte("server-uid/account-42")
	token := SealSettingsRevision(ctx, binding, time.Unix(123, 456))
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(data) == 0 {
		t.Fatal("invalid reference revision")
	}
	data[len(data)-1] ^= 1
	aead, ok := settingsRevisionCipher(ctx)
	if !ok {
		t.Fatal("missing revision cipher")
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]string{
		"empty":            "",
		"oversized":        strings.Repeat("A", 129),
		"invalid encoding": "!?",
		"truncated":        token[:4],
		"nonce only":       base64.RawURLEncoding.EncodeToString(nonce),
		"truncated tag":    base64.RawURLEncoding.EncodeToString(data[:aead.NonceSize()+aead.Overhead()-1]),
		"padding":          token + "=",
		"newline":          token + "\n",
		"tampered":         base64.RawURLEncoding.EncodeToString(data),
		"invalid time":     base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte("invalid time"), binding)),
	} {
		if got, ok := OpenSettingsRevision(ctx, binding, invalid); ok || !got.IsZero() {
			t.Errorf("accepted %s revision", name)
		}
	}
}
