package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

const (
	testJWTHeader = "X-Proxy-Jwt"
	testJWTLogout = "/proxy/logout"
)

// jwtFixture is a panel behind a fake identity-aware proxy that signs tokens
// for the audience "panel".
type jwtFixture struct {
	t        *testing.T
	idp      *fakeIDP
	j        *JWT
	store    *db.Store
	sessions *SessionStore
	rec      *decisionRecorder
}

func newJWTFixture(t *testing.T, pol *ProviderPolicy) *jwtFixture {
	t.Helper()
	idp := newFakeIDP(t, "panel")
	j, err := NewJWT(t.Context(), JWTConfig{
		Header: testJWTHeader, Issuer: idp.issuer(), Audience: "panel",
		JWKSURL: idp.issuer() + "/jwks", LogoutURL: testJWTLogout, Policy: pol,
	})
	if err != nil {
		t.Fatalf("NewJWT: %v", err)
	}
	store := newAuthDB(t)
	store.JWTIssuer = idp.issuer()
	sessions := NewSessionStore(store)
	sessions.AttachJWT(j)
	rec := &decisionRecorder{}
	j.signIn.AttachAuditWriteSyncFunc(rec.write)
	return &jwtFixture{t: t, idp: idp, j: j, store: store, sessions: sessions, rec: rec}
}

type proxyClaims struct {
	jwt.Claims
	Email string `json:"email,omitempty"`
}

// claims are valid for sub, whose email is sub@example.com.
func (f *jwtFixture) claims(sub string) proxyClaims {
	now := time.Now()
	return proxyClaims{
		Claims: jwt.Claims{
			Issuer: f.idp.issuer(), Subject: sub, Audience: jwt.Audience{"panel"},
			Expiry: jwt.NewNumericDate(now.Add(time.Hour)), IssuedAt: jwt.NewNumericDate(now),
		},
		Email: sub + "@example.com",
	}
}

func (f *jwtFixture) sign(c proxyClaims) string {
	f.t.Helper()
	raw, err := jwt.Signed(f.idp.signer).Claims(c).Serialize()
	if err != nil {
		f.t.Fatalf("sign: %v", err)
	}
	return raw
}

func (f *jwtFixture) do(h http.Handler, method, path, token string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequestWithContext(f.t.Context(), method, path, nil)
	if token != "" {
		req.Header.Set(testJWTHeader, token)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func (f *jwtFixture) signIn(token string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(f.j.HandleSignIn(f.sessions), http.MethodPost, "/auth/jwt", token)
}

// me calls a protected route and returns the username it ran as.
func (f *jwtFixture) me(token string, cookies ...*http.Cookie) (*httptest.ResponseRecorder, string) {
	f.t.Helper()
	name := ""
	h := f.sessions.Authenticate(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		name = UserFromContext(req.Context()).Username
	}))
	return f.do(h, http.MethodGet, "/users/me", token, cookies...), name
}

func jwtSessionCookie(t *testing.T, rr *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rr.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	t.Fatalf("code=%d, no session cookie", rr.Code)
	return nil
}

func emailRules() *ProviderPolicy {
	return &ProviderPolicy{
		GroupsClaim: "email", DefaultRole: "deny",
		Rules: []RoleRule{{Group: "ann@example.com", Role: "admin"}, {Group: "bob@example.com", Role: "viewer"}},
	}
}

func TestJWTSignIn(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	token := f.sign(f.claims("ann"))

	// Without a session, the 401 tells the dashboard to try the token.
	rr, _ := f.me(token)
	if rr.Code != http.StatusUnauthorized || rr.Header().Get(signInHeader) != "jwt" {
		t.Fatalf("code=%d offer=%q, want 401 with the offer", rr.Code, rr.Header().Get(signInHeader))
	}
	rr = f.signIn(token)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("sign-in: code=%d body=%q, want 204", rr.Code, rr.Body)
	}
	if rr, name := f.me(token, jwtSessionCookie(t, rr)); rr.Code != http.StatusOK || name != "ann@example.com" {
		t.Fatalf("code=%d user=%q, want ann@example.com", rr.Code, name)
	}
	var role string
	if err := f.store.DB.QueryRowContext(t.Context(), `SELECT role FROM users WHERE username = 'ann@example.com'`).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("role=%q err=%v, want admin", role, err)
	}
	if len(f.rec.reasons) != 1 || !strings.Contains(f.rec.reasons[0], "provider=jwt") {
		t.Fatalf("audit = %v, want one decision by provider jwt", f.rec.reasons)
	}

	// The same person signs in to the same account.
	f.signIn(token)
	var users int
	if err := f.store.DB.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM users`).Scan(&users); err != nil || users != 1 {
		t.Fatalf("users=%d err=%v, want 1", users, err)
	}
}

func TestJWTSignInRefusesUnusableTokens(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	edit := func(change func(*proxyClaims)) string {
		c := f.claims("ann")
		change(&c)
		return f.sign(c)
	}
	good := f.sign(f.claims("ann"))
	hs, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.HS256, Key: []byte(strings.Repeat("k", 32))},
		(&jose.SignerOptions{}).WithHeader("kid", "test-key"))
	if err != nil {
		t.Fatal(err)
	}
	shared, err := jwt.Signed(hs).Claims(f.claims("ann")).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{
		"missing":        "",
		"not a token":    "ann@example.com",
		"other key":      newJWTFixture(t, nil).sign(f.claims("ann")),
		"shared secret":  shared,
		"no signature":   good[:strings.LastIndex(good, ".")+1],
		"other issuer":   edit(func(c *proxyClaims) { c.Issuer = "https://other.example.com" }),
		"other audience": edit(func(c *proxyClaims) { c.Audience = jwt.Audience{"another-app"} }),
		"expired":        edit(func(c *proxyClaims) { c.Expiry = jwt.NewNumericDate(time.Now().Add(-time.Minute)) }),
		"no person":      edit(func(c *proxyClaims) { c.Subject = "" }),
	} {
		t.Run(name, func(t *testing.T) {
			rr := f.signIn(token)
			if rr.Code != http.StatusUnauthorized || len(rr.Result().Cookies()) != 0 {
				t.Fatalf("code=%d cookies=%v, want 401 and none", rr.Code, rr.Result().Cookies())
			}
		})
	}
}

func TestJWTSignInRefusesPeopleWithoutARole(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	rr := f.signIn(f.sign(f.claims("eve")))
	if rr.Code != http.StatusForbidden || !strings.Contains(rr.Body.String(), "login not permitted") {
		t.Fatalf("code=%d body=%q, want the generic 403", rr.Code, rr.Body)
	}
	if len(rr.Result().Cookies()) != 0 {
		t.Fatal("refused sign-in set a cookie")
	}
}

// A browser shared by two people keeps its panel cookie when only the proxy's
// login changes. The session must not carry over.
func TestJWTSessionEndsForAnotherPerson(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	ann := f.sign(f.claims("ann"))
	session := jwtSessionCookie(t, f.signIn(ann))

	rr, _ := f.me(f.sign(f.claims("bob")), session)
	if rr.Code != http.StatusUnauthorized || rr.Header().Get(signInHeader) != "jwt" {
		t.Fatalf("bob with ann's session: code=%d offer=%q, want 401 with the offer", rr.Code, rr.Header().Get(signInHeader))
	}
	// Streams outlive the token they were opened with.
	expired := f.claims("ann")
	expired.Expiry = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	for name, token := range map[string]string{"same person": ann, "no token": "", "expired token": f.sign(expired)} {
		if rr, _ := f.me(token, session); rr.Code != http.StatusOK {
			t.Errorf("%s: code=%d, want 200", name, rr.Code)
		}
	}
}

func TestJWTLeavesPasswordSessionsAlone(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	seedUser(t, f.store, "root", "correct horse battery", "admin")
	var id int64
	if err := f.store.DB.QueryRowContext(t.Context(), `SELECT id FROM users WHERE username = 'root'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	raw, _, err := f.sessions.Create(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: sessionCookie, Value: raw}
	if rr, name := f.me(f.sign(f.claims("bob")), session); rr.Code != http.StatusOK || name != "root" {
		t.Fatalf("code=%d user=%q, want root", rr.Code, name)
	}
	if rr := f.do(f.sessions.HandleLogout(), http.MethodPost, "/auth/logout", "", session); rr.Code != http.StatusNoContent {
		t.Fatalf("logout code=%d, want 204", rr.Code)
	}
}

// The proxy may pass on the ID token of the same identity provider that OIDC
// uses, so an OIDC session's account can be linked to the proxy's issuer.
func TestJWTLeavesOIDCSessionsWithTheSameIssuerAlone(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	ann := f.sign(f.claims("ann"))
	f.signIn(ann)
	var id, epoch int64
	if err := f.store.DB.QueryRowContext(t.Context(),
		`SELECT id, session_epoch FROM users WHERE username = 'ann@example.com'`).Scan(&id, &epoch); err != nil {
		t.Fatal(err)
	}
	// The OIDC callback creates its session this way.
	raw, _, err := f.sessions.createAtEpoch(t.Context(), id, epoch)
	if err != nil {
		t.Fatal(err)
	}
	session := &http.Cookie{Name: sessionCookie, Value: raw}
	bob := f.sign(f.claims("bob"))
	if rr, name := f.me(bob, session); rr.Code != http.StatusOK || name != "ann@example.com" {
		t.Fatalf("code=%d user=%q, want ann@example.com", rr.Code, name)
	}
	if rr := f.do(f.sessions.HandleLogout(), http.MethodPost, "/auth/logout", bob, session); rr.Code != http.StatusNoContent {
		t.Fatalf("logout code=%d, want 204", rr.Code)
	}
}

func TestJWTLogoutGoesToTheProxy(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	token := f.sign(f.claims("ann"))
	session := jwtSessionCookie(t, f.signIn(token))
	rr := f.do(f.sessions.HandleLogout(), http.MethodPost, "/auth/logout", token, session)
	var body logoutResp
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil || rr.Code != http.StatusOK || body.Redirect != testJWTLogout {
		t.Fatalf("code=%d body=%q err=%v, want 200 with %s", rr.Code, rr.Body, err, testJWTLogout)
	}
	if rr, _ := f.me(token, session); rr.Code != http.StatusUnauthorized {
		t.Fatalf("after logout: code=%d, want 401", rr.Code)
	}
}

// The panel's session can end first, while the proxy still vouches for the
// person. Signing out must then end the proxy's session all the same.
func TestJWTLogoutWithoutALiveSession(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	token := f.sign(f.claims("ann"))
	session := jwtSessionCookie(t, f.signIn(token))
	if _, err := f.store.DB.ExecContext(t.Context(), `DELETE FROM sessions`); err != nil {
		t.Fatal(err)
	}
	expired := f.claims("ann")
	expired.Expiry = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	for _, tc := range []struct {
		name, token string
		cookies     []*http.Cookie
		want        int
	}{
		{"cleaned-up session", token, []*http.Cookie{session}, http.StatusOK},
		{"no cookie", token, nil, http.StatusOK},
		{"no token", "", []*http.Cookie{session}, http.StatusNoContent},
		{"expired token", f.sign(expired), []*http.Cookie{session}, http.StatusNoContent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rr := f.do(f.sessions.HandleLogout(), http.MethodPost, "/auth/logout", tc.token, tc.cookies...)
			if rr.Code != tc.want {
				t.Fatalf("code=%d body=%q, want %d", rr.Code, rr.Body, tc.want)
			}
		})
	}
}

// An administrator who signs in through the proxy counts as one who can.
func TestJWTAdminIsUsable(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	f.signIn(f.sign(f.claims("ann")))
	if n, err := f.store.UsablePrimaryAdminCount(t.Context(), f.store.DB); err != nil || n != 1 {
		t.Fatalf("usable administrators = %d, %v, want 1", n, err)
	}
	f.store.JWTIssuer = ""
	if n, err := f.store.UsablePrimaryAdminCount(t.Context(), f.store.DB); err != nil || n != 0 {
		t.Fatalf("with JWT off = %d, %v, want 0", n, err)
	}
}

// JWT authentication can be the only sign-in method.
func TestJWTAsTheOnlySignInMethod(t *testing.T) {
	f := newJWTFixture(t, emailRules())
	reg := NewRegistry(f.store, nil, nil, "", nil)
	reg.AttachJWT("")
	for _, config := range []string{`{"providers":[{"name":"local","kind":"local","enabled":false}]}`, `{"providers":[]}`} {
		if _, err := f.store.DB.ExecContext(t.Context(),
			`INSERT INTO config(key, value) VALUES ('auth', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, config); err != nil {
			t.Fatal(err)
		}
		got := reg.Enabled(t.Context())
		if len(got) != 1 || got[0].Kind != "jwt" || got[0].Label() != "Single sign-on" {
			t.Fatalf("%s: methods = %+v, want only jwt", config, got)
		}
		if reg.LocalEnabled(t.Context()) {
			t.Fatalf("%s: password sign-in is still on", config)
		}
		if rr := f.signIn(f.sign(f.claims("ann"))); rr.Code != http.StatusNoContent {
			t.Fatalf("%s: sign-in code=%d, want 204", config, rr.Code)
		}
	}
}

func TestJWTConfigValidate(t *testing.T) {
	valid := JWTConfig{
		Header: "Cf-Access-Jwt-Assertion", Issuer: "https://team.example.com", Audience: "aud",
		JWKSURL: "https://team.example.com/certs", LogoutURL: "/cdn-cgi/access/logout",
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config: %v", err)
	}
	for name, change := range map[string]func(*JWTConfig){
		"header with a space":    func(c *JWTConfig) { c.Header = "X Jwt" },
		"the panel's own header": func(c *JWTConfig) { c.Header = "authorization" },
		"no issuer":              func(c *JWTConfig) { c.Issuer = "" },
		"no audience":            func(c *JWTConfig) { c.Audience = " " },
		"plain http keys":        func(c *JWTConfig) { c.JWKSURL = "http://team.example.com/certs" },
		"no logout URL":          func(c *JWTConfig) { c.LogoutURL = "" },
		"script logout URL":      func(c *JWTConfig) { c.LogoutURL = "javascript:alert(1)" },
		"other-host logout path": func(c *JWTConfig) { c.LogoutURL = "//evil.example.com" },
	} {
		t.Run(name, func(t *testing.T) {
			c := valid
			change(&c)
			if _, err := NewJWT(context.Background(), c); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}
