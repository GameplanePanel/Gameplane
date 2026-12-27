package auth

import (
	"context"
	"net/http"
	"reflect"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
)

type streamSessionKey struct{}

type streamSessionCheck struct {
	recheck func(context.Context) bool
	bound   bool
}
type streamPolicyKey struct{}
type streamCredentialKey struct{}
type streamTickKey struct{}

// WithStreamPolicy records which authority the route rechecks. A resource
// binding supplies its own live grant validator and passes an empty panel key.
// An unbound panel operation supplies its exact primary permission instead.
func WithStreamPolicy(ctx context.Context, panelPermission string) context.Context {
	return context.WithValue(ctx, streamPolicyKey{}, panelPermission)
}

// StreamTick is true only during an open stream's periodic grant check.
// Admission, handoff and mutation checks still use the full resolver.
func StreamTick(ctx context.Context) bool {
	tick, _ := ctx.Value(streamTickKey{}).(bool)
	return tick
}

// RevalidateStreamSession checks the original credential again at stream
// handoff, after potentially slow upstream setup. The binding is checked
// separately. A handler outside the stream middleware has no extra check.
func RevalidateStreamSession(ctx context.Context) bool {
	check, _ := ctx.Value(streamSessionKey{}).(streamSessionCheck)
	return ctx.Err() == nil && (check.recheck == nil || check.recheck(ctx))
}

// RevalidateBoundStreamSession requires both a live credential and an
// operation bound before the stream validator was installed. A stream
// mounted without either middleware cannot safely wait for periodic checks.
func RevalidateBoundStreamSession(ctx context.Context) bool {
	check, _ := ctx.Value(streamSessionKey{}).(streamSessionCheck)
	return check.bound && check.recheck != nil && ctx.Err() == nil && check.recheck(ctx)
}

// RevalidateStreams bounds how long a stream can outlive its session, SQL
// permissions, or a resource grant bound by the preceding RBAC middleware.
func (s *SessionStore) RevalidateStreams(isStream func(*http.Request) bool, interval time.Duration, grantValid func(context.Context, int64) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !isStream(req) {
				next.ServeHTTP(w, req)
				return
			}
			initial := UserFromContext(req.Context())
			panelPermission, scoped := req.Context().Value(streamPolicyKey{}).(string)
			recheck, ok := s.streamRecheck(req)
			if !ok || initial == nil {
				httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
				return
			}
			sessionValid := func(ctx context.Context) bool {
				check, stop := context.WithTimeout(ctx, interval)
				defer stop()
				if scoped {
					// The resource validator loads the target's grants. Looking up
					// every other registration here also couples their availability.
					check = context.WithValue(check, streamCredentialKey{}, true)
				}
				active, found := recheck(check)
				if !found || active == nil || active.ID != initial.ID || check.Err() != nil {
					return false
				}
				if !scoped {
					// Older callers without an exact grant binding must still fail
					// closed if their original SQL authority changes.
					return active.Role == initial.Role && reflect.DeepEqual(active.Perms, initial.Perms)
				}
				if initial.IsPrimaryAdmin() && !active.IsPrimaryAdmin() {
					return false
				}
				return panelPermission == "" || active.Can(panelPermission, false, "", "")
			}
			validation := streamSessionCheck{recheck: sessionValid, bound: scoped && grantValid != nil}
			ctx, cancel := context.WithCancel(context.WithValue(req.Context(), streamSessionKey{}, validation))
			defer cancel()
			go func() {
				ticker := time.NewTicker(interval)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						check, stop := context.WithTimeout(ctx, interval)
						// A stalled checker must not keep the stream alive past its deadline.
						stopCancel := context.AfterFunc(check, cancel)
						tick := context.WithValue(check, streamTickKey{}, true)
						valid := sessionValid(check) && grantValid != nil && grantValid(tick, initial.ID) && check.Err() == nil
						stopCancel()
						stop()
						if !valid {
							cancel()
							return
						}
					}
				}
			}()
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	}
}

// streamRecheck repeats the lookup of the original browser cookie, MCP
// token or SFTP session token for as long as the stream remains open.
// SFTP requests carry no cookie, so their transfers are re-checked against the SFTP session row, which
// revocation, expiry and the owner's session epoch all reach. ok is false when the request carries
// neither credential.
func (s *SessionStore) streamRecheck(req *http.Request) (func(context.Context) (*User, bool), bool) {
	if id, isMCP := MCPTokenFromContext(req.Context()); isMCP {
		raw, ok := bearerMCPToken(req)
		if !ok {
			return nil, false
		}
		return func(ctx context.Context) (*User, bool) {
			u, current, err := s.lookupMCPToken(ctx, raw)
			return u, err == nil && current == id
		}, true
	}
	if caller, isSFTP := SFTPCallerFromContext(req.Context()); isSFTP && caller.SessionID != 0 {
		raw, ok := bearerSFTPSession(req)
		if !ok {
			return nil, false
		}
		sessionID := caller.SessionID
		return func(ctx context.Context) (*User, bool) {
			u, sess, err := s.LookupSFTPSessionToken(ctx, raw)
			if err != nil || sess.ID != sessionID {
				return nil, false
			}
			// A running transfer is use of the session: slide it (at most once a minute), so a
			// long upload or download is not cut when the 15-minute lifetime runs out mid-stream.
			s.slideSFTPSession(ctx, sessionID)
			return u, true
		}, true
	}
	cookie, err := req.Cookie(sessionCookie)
	if err != nil {
		return nil, false
	}
	return func(ctx context.Context) (*User, bool) {
		u, _, err := s.lookup(ctx, cookie.Value)
		return u, err == nil
	}, true
}
