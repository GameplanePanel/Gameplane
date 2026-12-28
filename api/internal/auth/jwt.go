package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/GameplanePanel/gameplane/api/internal/httperr"
	"github.com/GameplanePanel/gameplane/api/internal/messages"
	"github.com/GameplanePanel/gameplane/netguard"
)

// JWTProviderName names JWT authentication in the list of sign-in methods and
// in role-decision audit events.
const JWTProviderName = "jwt"

// signInHeader is set on a 401 when the request carried a proxy token, so the
// dashboard knows that POST /auth/jwt can sign this visitor in.
const signInHeader = "X-Gameplane-Sign-In"

// jwtSigningAlgs are the accepted signature algorithms. All are asymmetric:
// "none" and the shared-secret HS* family must never verify a proxy token.
var jwtSigningAlgs = []string{
	oidc.RS256, oidc.RS384, oidc.RS512,
	oidc.ES256, oidc.ES384, oidc.ES512,
	oidc.PS256, oidc.PS384, oidc.PS512,
	oidc.EdDSA,
}

var jwtHeaderName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

var (
	errNoJWT         = errors.New("no proxy token on the request")
	errJWTNoIdentity = errors.New("proxy token names no user")
)

// JWTConfig configures sign-in with a signed JWT that an identity-aware proxy
// in front of the panel adds to every request.
type JWTConfig struct {
	// Header is the request header that carries the token.
	Header string
	// Issuer and Audience must equal the token's iss and one of its aud values.
	Issuer   string
	Audience string
	// JWKSURL serves the proxy's public signing keys.
	JWKSURL string
	// LogoutURL ends the proxy's own session: an absolute path on the panel's
	// host, or an https URL.
	LogoutURL string
	// Policy maps the token's groups claim to panel roles.
	Policy *ProviderPolicy
}

// Validate reports the first setting that cannot work. It makes no request.
func (c JWTConfig) Validate() error {
	switch {
	case !jwtHeaderName.MatchString(c.Header):
		return errors.New("header must be a header name made of letters, digits and dashes")
	case strings.EqualFold(c.Header, "Authorization"), strings.EqualFold(c.Header, "Cookie"):
		// The panel reads its own credentials from these.
		return fmt.Errorf("header must not be %s", c.Header)
	case c.Issuer == "":
		return errors.New("issuer is required")
	case strings.TrimSpace(c.Audience) == "":
		// Without it, a token for any other app behind the same proxy would do.
		return errors.New("audience is required")
	case netguard.RequireHTTPS(c.JWKSURL) != nil:
		return errors.New("JWKS URL must be an https:// URL")
	case !validLogoutURL(c.LogoutURL):
		return errors.New("logout URL is required and must be an absolute path or an https:// URL")
	}
	return nil
}

func validLogoutURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || strings.Contains(raw, `\`) {
		return false
	}
	if u.Scheme == "" {
		return u.Host == "" && strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//")
	}
	return u.Scheme == "https" && u.Host != ""
}

// JWT signs people in with the token an identity-aware proxy adds to each
// request. The proxy has already authenticated them, so there is no redirect.
type JWT struct {
	header    string
	issuer    string
	logoutURL string
	verifier  *oidc.IDTokenVerifier
	// signIn applies the same account, role and audit rules as an OIDC
	// callback. Only its policy, store and committer are used.
	signIn *OIDC
}

// NewJWT returns a JWT authenticator. ctx must live as long as the process:
// it carries the key refreshes. Keys are fetched on first use, so the proxy
// need not be reachable at startup.
func NewJWT(ctx context.Context, cfg JWTConfig) (*JWT, error) {
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("configure JWT authentication: %w", err)
	}
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(ctx, oidcHTTPClient), cfg.JWKSURL)
	return &JWT{
		header:    cfg.Header,
		issuer:    cfg.Issuer,
		logoutURL: cfg.LogoutURL,
		verifier: oidc.NewVerifier(cfg.Issuer, keys, &oidc.Config{
			ClientID:             cfg.Audience,
			SupportedSigningAlgs: jwtSigningAlgs,
		}),
		signIn: &OIDC{policy: cfg.Policy, providerName: JWTProviderName},
	}, nil
}

// AttachRoleDecisionCommitter sets the atomic role and audit writer.
func (j *JWT) AttachRoleDecisionCommitter(fn RoleDecisionCommitter) {
	j.signIn.AttachRoleDecisionCommitter(fn)
}

// AttachJWT turns on JWT authentication for this store's sessions.
func (s *SessionStore) AttachJWT(j *JWT) {
	j.signIn.AttachStore(s.db)
	s.jwt = j
}

// offerJWT marks a 401 so the dashboard tries POST /auth/jwt instead of
// showing the login page. Other visitors' responses stay unchanged.
func (s *SessionStore) offerJWT(w http.ResponseWriter, req *http.Request) {
	if s.jwt.presented(req) {
		w.Header().Set(signInHeader, JWTProviderName)
	}
}

// presented reports whether the request carries a proxy token, valid or not.
func (j *JWT) presented(req *http.Request) bool {
	return j != nil && req.Header.Get(j.header) != ""
}

// verify checks the token's signature, issuer, audience and validity period.
// A token without a subject, such as one for a service account, is refused:
// there is no person to sign in.
func (j *JWT) verify(req *http.Request) (*oidc.IDToken, error) {
	if !j.presented(req) {
		return nil, errNoJWT
	}
	tok, err := j.verifier.Verify(req.Context(), req.Header.Get(j.header))
	if err != nil {
		return nil, fmt.Errorf("verify proxy token: %w", err)
	}
	if tok.Subject == "" {
		return nil, errJWTNoIdentity
	}
	return tok, nil
}

// HandleSignIn serves POST /auth/jwt: it turns the proxy's token into a
// browser session. 401 means the token cannot be used, 403 that the person is
// known but not allowed in. Neither says why.
func (j *JWT) HandleSignIn(sessions *SessionStore) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		tok, err := j.verify(req)
		if err != nil {
			if !errors.Is(err, errNoJWT) {
				// go-oidc's errors carry claims at most, never the token.
				slog.WarnContext(req.Context(), "jwt sign-in", "err", err)
			}
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		var profile oidcProfile
		var claims map[string]any
		if err := errors.Join(tok.Claims(&profile), tok.Claims(&claims)); err != nil {
			slog.WarnContext(req.Context(), "jwt claim parse", "err", err)
			httperr.WriteMessage(w, req, messages.New("server.common.unauthenticated", nil))
			return
		}
		policy := j.signIn.policy
		claim := ""
		if policy != nil {
			claim = policy.GroupsClaim
		}
		decision := decideRole(extractGroups(claims, claim), policy)
		// The policy is fixed at startup, so there is nothing to recheck.
		callback := oidcCallback{
			path:  req.URL.Path,
			check: func(context.Context, *sql.Tx) error { return nil },
		}
		user, outcome, err := j.signIn.applySignIn(req.Context(), tok.Issuer, profile, decision, policy.MappingOn(), callback)
		if err != nil {
			slog.ErrorContext(req.Context(), "jwt sign-in", "err", err)
			httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
			return
		}
		if outcome.Refused() {
			slog.WarnContext(req.Context(), "jwt login refused", "subject", tok.Subject, "result", outcome.Result)
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login not permitted"))
			return
		}
		session, csrf, err := sessions.createWithMethod(req.Context(), user.ID, user.sessionEpoch, JWTProviderName)
		if errors.Is(err, errSessionInvalid) {
			httperr.WriteCode(w, req, http.StatusForbidden, errors.New("login not permitted"))
			return
		}
		if err != nil {
			slog.ErrorContext(req.Context(), "jwt session create", "err", err)
			httperr.WriteMessage(w, req, messages.New("server.generic.503", nil))
			return
		}
		SetActor(req.Context(), user.Username)
		setSessionCookie(w, session, sessionTTL)
		setCSRFCookie(w, csrf, sessionTTL)
		w.WriteHeader(http.StatusNoContent)
	}
}

// otherPerson reports whether the proxy vouches for someone other than the
// session's user, as when two people share a browser and only the proxy's
// login changed. Call it only for sessions that a proxy token started: a
// password or OIDC session was a deliberate choice, even when OIDC uses the
// proxy's issuer. A missing or expired token is not a mismatch, because the
// session has its own expiry and a long-lived stream keeps the headers it was
// opened with.
func (j *JWT) otherPerson(req *http.Request, userID int64) (bool, error) {
	if !j.presented(req) {
		return false, nil
	}
	tok, err := j.verify(req)
	if tok == nil {
		slog.DebugContext(req.Context(), "jwt not usable for an existing session", "err", err)
		return false, nil
	}
	var linked, same int
	if err := j.signIn.db.DB.QueryRowContext(req.Context(),
		`SELECT COUNT(*), COALESCE(SUM(CASE WHEN subject = ? THEN 1 ELSE 0 END), 0)
		 FROM oidc_links WHERE user_id = ? AND issuer = ?`, tok.Subject, userID, j.issuer,
	).Scan(&linked, &same); err != nil {
		return false, fmt.Errorf("match proxy identity: %w", err)
	}
	return linked > 0 && same == 0, nil
}

// logoutRedirect returns the proxy's logout URL when a proxy token started the
// session. Without that second step the proxy would sign the person straight
// back in. A session that has already expired leaves nothing to look up, so then
// a valid token on the request decides.
func (s *SessionStore) logoutRedirect(req *http.Request, digest string) (string, error) {
	if s.jwt == nil {
		return "", nil
	}
	var method string
	err := s.db.DB.QueryRowContext(req.Context(),
		`SELECT sign_in_method FROM sessions WHERE token = ?`, digest).Scan(&method)
	if errors.Is(err, sql.ErrNoRows) {
		if tok, _ := s.jwt.verify(req); tok != nil {
			method = JWTProviderName
		}
	} else if err != nil {
		return "", fmt.Errorf("read sign-in method: %w", err)
	}
	if method != JWTProviderName {
		return "", nil
	}
	return s.jwt.logoutURL, nil
}
