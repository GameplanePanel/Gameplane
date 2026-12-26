package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func referenceKey(ctx context.Context) []byte {
	key := loginDeviceKey
	if state, _ := ctx.Value(runtimeKey{}).(*sharedAuth); state != nil {
		key = state.deviceKey
	}
	return key
}

// PlayerReference binds a current player identity to the selecting account,
// operation and verified workload. PostgreSQL replicas use the shared key.
func PlayerReference(ctx context.Context, user int64, target [3]string, action, identity string, expiry int64) string {
	if user <= 0 || ctx.Err() != nil {
		return ""
	}
	// A missing UID must never turn the signature into a name-based grant.
	// JSON substitutes the same replacement character for invalid UTF-8,
	// so require a lossless identity before computing the MAC.
	for _, field := range []string{target[0], target[1], target[2], action, identity} {
		if strings.TrimSpace(field) == "" || !utf8.ValidString(field) {
			return ""
		}
	}
	key := referenceKey(ctx)
	if len(key) != sha256.Size {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("gameplane-player-reference-v1\x00"))
	_ = json.NewEncoder(mac).Encode([]any{user, target, action, identity, expiry})
	return strconv.FormatInt(expiry, 10) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// MatchesPlayerReference verifies the operation, expiry and current identity.
func MatchesPlayerReference(ctx context.Context, user int64, target [3]string, action, identity, value string) bool {
	end, _, ok := strings.Cut(value, ".")
	expiry, err := strconv.ParseInt(end, 10, 64)
	now := time.Now().Unix()
	return ok && err == nil && expiry > now && expiry <= now+60 && hmac.Equal([]byte(value), []byte(PlayerReference(ctx, user, target, action, identity, expiry)))
}
