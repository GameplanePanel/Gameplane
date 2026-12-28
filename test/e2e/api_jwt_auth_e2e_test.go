//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Match api.jwt in deploy/kind/e2e.sh.
const (
	jwtProxyHeader    = "X-E2E-Proxy-Jwt"
	jwtProxyLogoutURL = "/e2e-proxy/logout"
)

// proxyVisitor is a browser behind an identity-aware proxy. The proxy adds the
// token to every request, whatever cookies the browser holds.
type proxyVisitor struct {
	t       *testing.T
	apiBase string
	cli     *http.Client
	token   string
}

// jwtProxyToken gets a signed token for sub from the in-cluster fake IdP, which
// here stands in for the proxy.
func jwtProxyToken(t *testing.T, idpBase, sub string) string {
	t.Helper()
	cli := &http.Client{Timeout: 30 * time.Second, CheckRedirect: oidcNoRedirect, Transport: fixtureTLSTransport(t)}
	authorize := oidcDo(t, cli, http.MethodGet, idpBase+"/authorize?"+url.Values{
		"redirect_uri": {ssoRulesFakeIDPRedirect},
		"state":        {"unused"},
		"sub":          {sub},
		"email":        {sub + "@e2e.example"},
	}.Encode(), nil)
	_ = authorize.Body.Close()
	callback, err := url.Parse(authorize.Header.Get("Location"))
	if err != nil || callback.Query().Get("code") == "" {
		t.Fatalf("fake idp authorize status = %d, want a redirect with a code", authorize.StatusCode)
	}
	// The fake IdP reads the code from the query string as well as from a form.
	resp := oidcDo(t, cli, http.MethodPost, idpBase+"/token?"+url.Values{"code": {callback.Query().Get("code")}}.Encode(), nil)
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.IDToken == "" {
		t.Fatalf("fake idp token status = %d, want an ID token", resp.StatusCode)
	}
	return body.IDToken
}

// do sends one request with the proxy's token and the browser's cookies.
// Failures never print the token.
func (v *proxyVisitor) do(method, path string) *http.Response {
	v.t.Helper()
	req, err := http.NewRequestWithContext(v.t.Context(), method, v.apiBase+path, nil)
	if err != nil {
		v.t.Fatalf("build %s %s: %v", method, path, err)
	}
	if v.token != "" {
		req.Header.Set(jwtProxyHeader, v.token)
	}
	resp, err := v.cli.Do(req)
	if err != nil {
		v.t.Fatalf("%s %s: %v", method, path, err)
	}
	return resp
}

// wantOffer checks that the API refuses the visitor and offers JWT sign-in.
func (v *proxyVisitor) wantOffer(when string) {
	v.t.Helper()
	resp := v.do(http.MethodGet, "/users/me")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("X-Gameplane-Sign-In") != "jwt" {
		v.t.Fatalf("%s: status = %d offer = %q, want 401 offering jwt", when, resp.StatusCode, resp.Header.Get("X-Gameplane-Sign-In"))
	}
}

func (v *proxyVisitor) signIn() {
	v.t.Helper()
	resp := v.do(http.MethodPost, "/auth/jwt")
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		v.t.Fatalf("POST /auth/jwt status = %d, want 204", resp.StatusCode)
	}
}

func (v *proxyVisitor) me() oidcPanelUser {
	v.t.Helper()
	resp := v.do(http.MethodGet, "/users/me")
	defer func() { _ = resp.Body.Close() }()
	var me oidcPanelUser
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil || resp.StatusCode != http.StatusOK || me.ID <= 0 {
		v.t.Fatalf("GET /users/me status = %d, want 200 with a user", resp.StatusCode)
	}
	return me
}

// logout returns the status and where the browser must go next.
func (v *proxyVisitor) logout() (int, string) {
	v.t.Helper()
	resp := v.do(http.MethodPost, "/auth/logout")
	defer func() { _ = resp.Body.Close() }()
	var body struct {
		Redirect string `json:"redirect"`
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			v.t.Fatalf("decode logout response: %v", err)
		}
	}
	return resp.StatusCode, body.Redirect
}

// TestAPI_JWTSignIn covers sign-in with an identity-aware proxy's token over the
// real API: the offer, the sign-in, a different person at the proxy, and
// signing out at the proxy too.
//
// JWT authentication and the Helm OIDC provider share the fake IdP as issuer,
// so the last subtest also proves that an OIDC session is left alone.
//
// t.Parallel(): fresh unique subjects, 0 admin logins, one OIDC callback and
// two hits on JWTLimiter (burst 30).
func TestAPI_JWTSignIn(t *testing.T) {
	t.Parallel()
	apiBase, idpBase := oidcHelmPorts(t)
	stamp := time.Now().UnixNano()
	ann := jwtProxyToken(t, idpBase, fmt.Sprintf("e2e-jwt-ann-%d", stamp))
	bob := jwtProxyToken(t, idpBase, fmt.Sprintf("e2e-jwt-bob-%d", stamp))

	t.Run("sign in, switch person, sign out", func(t *testing.T) {
		v := &proxyVisitor{t: t, apiBase: apiBase, token: ann,
			cli: &http.Client{Jar: newInsecureCookieJar(), Timeout: 30 * time.Second}}
		v.wantOffer("before signing in")
		v.signIn()
		first := v.me()
		if first.Role != "viewer" {
			t.Fatalf("role = %q, want viewer (api.jwt.defaultRole)", first.Role)
		}

		// The browser keeps ann's cookies while the proxy now vouches for bob.
		v.token = bob
		v.wantOffer("with another person's session")
		v.signIn()
		if second := v.me(); second.ID == first.ID {
			t.Fatalf("both people got user %d", first.ID)
		}

		if status, redirect := v.logout(); status != http.StatusOK || redirect != jwtProxyLogoutURL {
			t.Fatalf("logout = %d %q, want 200 %q", status, redirect, jwtProxyLogoutURL)
		}
		v.wantOffer("after signing out")

		// The panel's session is gone, but the proxy's is not.
		if status, redirect := v.logout(); status != http.StatusOK || redirect != jwtProxyLogoutURL {
			t.Fatalf("logout without a session = %d %q, want 200 %q", status, redirect, jwtProxyLogoutURL)
		}
		v.token = ""
		if status, _ := v.logout(); status != http.StatusNoContent {
			t.Fatalf("logout without a token = %d, want 204", status)
		}
	})

	t.Run("unusable token", func(t *testing.T) {
		v := &proxyVisitor{t: t, apiBase: apiBase, token: ann[:strings.LastIndex(ann, ".")+1],
			cli: &http.Client{Jar: newInsecureCookieJar(), Timeout: 30 * time.Second}}
		resp := v.do(http.MethodPost, "/auth/jwt")
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized || len(resp.Cookies()) != 0 {
			t.Fatalf("status = %d with %d cookies, want 401 and none", resp.StatusCode, len(resp.Cookies()))
		}
	})

	t.Run("OIDC session with the same issuer", func(t *testing.T) {
		sub := fmt.Sprintf("e2e-jwt-oidc-%d", stamp)
		session, me := oidcHelmSession(t, apiBase, idpBase, sub, sub+"@e2e.example", []string{"some-unmapped-group"})
		v := &proxyVisitor{t: t, apiBase: apiBase, token: bob, cli: session.HTTP}
		if got := v.me(); got.ID != me.ID {
			t.Fatalf("user = %d, want the OIDC user %d", got.ID, me.ID)
		}
		if status, _ := v.logout(); status != http.StatusNoContent {
			t.Fatalf("logout = %d, want 204", status)
		}
	})
}
