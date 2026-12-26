package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"time"
)

func settingsRevisionCipher(ctx context.Context) (cipher.AEAD, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	key := referenceKey(ctx)
	if len(key) != sha256.Size {
		return nil, false
	}
	derived, err := hkdf.Key(sha256.New, key, nil, "gameplane-settings-revision-v1", 32)
	if err != nil {
		return nil, false
	}
	block, err := aes.NewCipher(derived)
	if err != nil {
		return nil, false
	}
	aead, err := cipher.NewGCM(block)
	return aead, err == nil
}

// SealSettingsRevision protects a heartbeat for an optimistic concurrency check.
// The server and account binding is authenticated separately from the token.
func SealSettingsRevision(ctx context.Context, binding []byte, heartbeat time.Time) string {
	if len(binding) == 0 {
		return ""
	}
	aead, ok := settingsRevisionCipher(ctx)
	if !ok {
		return ""
	}
	data, err := heartbeat.UTC().MarshalBinary()
	if err != nil {
		return ""
	}
	// Prefix a fresh nonce, preserving the NewGCMWithRandomNonce wire format.
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(aead.Seal(nonce, nonce, data, binding))
}

// OpenSettingsRevision recovers the reviewed heartbeat only for the same binding.
// A valid zero time represents a server without a heartbeat at review time.
func OpenSettingsRevision(ctx context.Context, binding []byte, token string) (time.Time, bool) {
	if len(binding) == 0 || len(token) == 0 || len(token) > 128 {
		return time.Time{}, false
	}
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != token {
		return time.Time{}, false
	}
	aead, ok := settingsRevisionCipher(ctx)
	if !ok || len(data) < aead.NonceSize()+aead.Overhead() {
		return time.Time{}, false
	}
	n := aead.NonceSize()
	plain, err := aead.Open(nil, data[:n], data[n:], binding)
	if err != nil {
		return time.Time{}, false
	}
	var heartbeat time.Time
	if err := heartbeat.UnmarshalBinary(plain); err != nil {
		return time.Time{}, false
	}
	return heartbeat, true
}
