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
)

// PlayerReference binds a current player identity to the selecting account,
// operation and verified workload. PostgreSQL replicas use the shared key.
func PlayerReference(ctx context.Context, user int64, target [3]string, action, identity string, expiry int64) string {
	key := loginDeviceKey
	if state, _ := ctx.Value(runtimeKey{}).(*sharedAuth); state != nil {
		key = state.deviceKey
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
