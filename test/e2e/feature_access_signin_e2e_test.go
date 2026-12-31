//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const featureAccessKeycloak = "e2e-features-keycloak"

// Sign-in settings are panel-wide, so this test is not parallel. It puts the
// saved sections back when it ends.
func TestFeatureAccess_SignInSettings(t *testing.T) {
	admin := featureAdmin(t)
	var sections map[string]json.RawMessage
	raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/admin/config", nil, http.StatusOK)
	if err := json.Unmarshal(raw, &sections); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	original := func(section string, fallback any) any {
		if v := sections[section]; len(v) > 0 && string(v) != "null" {
			return v
		}
		return fallback
	}
	restore := func(section string, value any) {
		ctx := context.WithoutCancel(t.Context())
		resp, body, err := admin.DoContext(ctx, http.MethodPut, "/admin/config/"+section, value)
		if err != nil {
			t.Errorf("restore %s settings: %v", section, err)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("restore %s settings: %d %s", section, resp.StatusCode, body)
		}
	}
	t.Cleanup(func() { restore("auth", original("auth", featureAccessLocalLogin(true))) })

	local := featureAccessLocalLogin(true)["providers"].([]any)[0]
	withProviders := func(providers ...any) map[string]any {
		return map[string]any{"providers": append([]any{local}, providers...)}
	}

	t.Run("helm_provider_is_read_only", func(t *testing.T) {
		helm := map[string]any{"name": "helm", "kind": "oidc", "enabled": true,
			"issuer": "https://idp.example.invalid", "clientID": "other"}
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/auth", withProviders(helm), http.StatusUnprocessableEntity)
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/auth/providers/helm/secret",
			map[string]any{"clientSecret": "x"}, http.StatusUnprocessableEntity)
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/admin/auth/providers/helm/secret", nil, http.StatusUnprocessableEntity)
	})

	t.Run("new_issuer_or_client_needs_a_new_secret_reference", func(t *testing.T) {
		name := featureAccessName("fa-idp")
		provider := func(name, issuer, clientID string) map[string]any {
			return map[string]any{"name": name, "kind": "oidc", "enabled": false, "issuer": issuer, "clientID": clientID}
		}
		secret := func(name, issuer, clientID string) {
			featureAccessDelete(t, admin, "/admin/auth/providers/"+name+"/secret")
			checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/auth/providers/"+name+"/secret",
				map[string]any{"clientSecret": "s", "kind": "oidc", "issuer": issuer, "clientID": clientID}, http.StatusOK)
		}
		const first, second = "https://one.example.invalid", "https://two.example.invalid"
		secret(name, first, "fa")
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/auth", withProviders(provider(name, first, "fa")), http.StatusOK)
		for _, changed := range []map[string]any{provider(name, second, "fa"), provider(name, first, "fb")} {
			checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/auth", withProviders(changed), http.StatusConflict)
		}
		secret(name+"b", second, "fa")
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/auth", withProviders(provider(name+"b", second, "fa")), http.StatusOK)
	})

	t.Run("most_privileged_mapping_wins_and_is_audited", func(t *testing.T) {
		suffix := featureAccessName("fa-map")
		operators, viewers := suffix+"-operators", suffix+"-viewers"
		body := withProviders()
		body["helmOverride"] = map[string]any{"roleMappings": map[string]any{
			"operator": []string{operators}, "viewer": []string{viewers},
		}}
		t.Cleanup(func() {
			featureAccessReset(t, admin, "operator")
			featureAccessReset(t, admin, "viewer")
		})
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/auth", body, http.StatusOK)

		apiBase, idpBase := oidcHelmPorts(t)
		email := suffix + "@example.invalid"
		t.Cleanup(func() { featureAccessRemoveByEmail(t, admin, email) })
		for _, c := range []struct {
			groups []string
			want   string
		}{
			{[]string{viewers}, "viewer"},
			{[]string{viewers, operators}, "operator"},
			{[]string{viewers, operators, oidcHelmAdminGroup}, "admin"},
		} {
			if got := oidcHelmLogin(t, apiBase, idpBase, suffix, email, c.groups); got != c.want {
				t.Fatalf("role for groups %v: %s, want %s", c.groups, got, c.want)
			}
		}
		featureAccessWaitAudit(t, admin, "assignment with its matched group", func(e featureAccessEvent) bool {
			return e.Target == email && strings.HasPrefix(e.Reason, "oidc role decision: provider=helm ") &&
				strings.Contains(e.Reason, " group="+operators+" role=operator ")
		})
		featureAccessWaitAudit(t, admin, "override set", func(e featureAccessEvent) bool {
			return e.Path == "/admin/config/auth" && e.Reason == "oidc role mapping override set: role=operator groups="+operators
		})
		featureAccessReset(t, admin, "operator")
		featureAccessWaitAudit(t, admin, "override reset", func(e featureAccessEvent) bool {
			return e.Path == "/admin/config/auth/role-mappings/operator" && e.Reason == "oidc role mapping override reset: role=operator"
		})
	})

	t.Run("keycloak_guide", func(t *testing.T) {
		const externalURL = "https://gameplane.e2e.example"
		password := recoveryRandom(t)
		featureAccessApply(t, "keycloak.yaml", map[string]string{"PASSWORD": password})
		featureAccessRollout(t, featureAccessSystemNS, featureAccessKeycloak)
		kc := featureAccessKeycloakClient(t, password)
		userPassword := recoveryRandom(t)
		suffix := featureAccessName("fa-kc")
		email := suffix + "@example.invalid"
		clientSecret := kc.configure(t, externalURL, suffix, email, userPassword)
		issuer := "https://" + featureAccessKeycloak + ".gameplane-system.svc:8443/realms/e2e"

		// Guide: set the external URL, add the provider, then sign in.
		general := original("general", map[string]any{"instanceName": "Gameplane", "externalURL": "", "defaultNamespace": featureAccessGames})
		t.Cleanup(func() { restore("general", general) })
		var settings map[string]any
		encoded, err := json.Marshal(general)
		if err != nil || json.Unmarshal(encoded, &settings) != nil {
			t.Fatalf("general settings: %v", err)
		}
		settings["externalURL"] = externalURL
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/general", settings, http.StatusOK)
		featureAccessDelete(t, admin, "/admin/auth/providers/keycloak/secret")
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/auth/providers/keycloak/secret",
			map[string]any{"clientSecret": clientSecret, "kind": "oidc", "issuer": issuer, "clientID": "gameplane"}, http.StatusOK)
		checkedWorkloadRequest(t, admin, http.MethodPut, "/admin/config/auth", withProviders(map[string]any{
			"name": "keycloak", "kind": "oidc", "displayName": "Keycloak", "enabled": true,
			"issuer": issuer, "clientID": "gameplane", "groupsClaim": "groups",
			"roleRules": []any{map[string]any{"group": "gameplane-ops", "role": "operator"}},
		}), http.StatusOK)
		t.Cleanup(func() { featureAccessRemoveByEmail(t, admin, email) })

		apiBase := featureAnonymous(t).BaseURL
		me := kc.signIn(t, apiBase, externalURL, suffix, userPassword)
		if me.Role != "operator" {
			t.Fatalf("Keycloak user in gameplane-ops signed in as %s", me.Role)
		}
	})
}

func featureAccessReset(t *testing.T, admin *APIClient, role string) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	resp, raw, err := admin.DoContext(ctx, http.MethodDelete, "/admin/config/auth/role-mappings/"+role, nil)
	if err != nil {
		t.Errorf("reset %s mapping: %v", role, err)
		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotFound {
		t.Errorf("reset %s mapping: %d %s", role, resp.StatusCode, raw)
	}
}

func featureAccessRemoveByEmail(t *testing.T, admin *APIClient, email string) {
	t.Helper()
	users := ssoRulesListUsers(t, admin)
	i := slices.IndexFunc(users, func(u ssoRulesUser) bool { return u.Email == email })
	if i < 0 {
		return
	}
	resp, _, err := admin.DoContext(context.WithoutCancel(t.Context()), http.MethodDelete, fmt.Sprintf("/users/%d", users[i].ID), nil)
	if err != nil {
		t.Errorf("remove %s: %v", email, err)
		return
	}
	_ = resp.Body.Close()
}

// featureAccessKC drives a Keycloak through a port-forward.
type featureAccessKC struct {
	base  string
	token string
	http  *http.Client
}

func featureAccessKeycloakClient(t *testing.T, password string) *featureAccessKC {
	t.Helper()
	port, stop := envInstance.PortForward(t, featureAccessSystemNS, "svc/"+featureAccessKeycloak, 8443)
	t.Cleanup(stop)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	kc := &featureAccessKC{
		base: fmt.Sprintf("https://127.0.0.1:%d", port),
		http: &http.Client{Jar: jar, Timeout: 30 * time.Second, CheckRedirect: oidcNoRedirect, Transport: fixtureTLSTransport(t)},
	}
	form := url.Values{"client_id": {"admin-cli"}, "grant_type": {"password"}, "username": {"e2e-kc-admin"}, "password": {password}}
	resp, raw := featureAccessSend(t, kc.http, http.MethodPost, kc.base+"/realms/master/protocol/openid-connect/token",
		form.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(raw, &token) != nil || token.AccessToken == "" {
		t.Fatalf("Keycloak admin token: %d", resp.StatusCode)
	}
	kc.token = token.AccessToken
	return kc
}

func (kc *featureAccessKC) call(t *testing.T, method, path string, body any, want int) []byte {
	t.Helper()
	encoded := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		encoded = string(b)
	}
	resp, raw := featureAccessSend(t, kc.http, method, kc.base+path, encoded,
		map[string]string{"Authorization": "Bearer " + kc.token, "Content-Type": "application/json"})
	if resp.StatusCode != want {
		t.Fatalf("Keycloak %s %s: %d %s", method, path, resp.StatusCode, raw)
	}
	return raw
}

// configure does the guide's steps in the Keycloak admin console: the client,
// its redirect URI, the group claim, and a user in a group. It returns the
// client secret from the Credentials tab.
func (kc *featureAccessKC) configure(t *testing.T, externalURL, username, email, password string) string {
	t.Helper()
	const realm = "/admin/realms/e2e"
	kc.call(t, http.MethodPost, "/admin/realms", map[string]any{"realm": "e2e", "enabled": true}, http.StatusCreated)
	kc.call(t, http.MethodPost, realm+"/clients", map[string]any{
		"clientId": "gameplane", "protocol": "openid-connect", "publicClient": false, "standardFlowEnabled": true,
		"redirectUris": []string{externalURL + "/auth/oidc/keycloak/callback"}, "webOrigins": []string{externalURL},
	}, http.StatusCreated)
	var clients []struct {
		ID string `json:"id"`
	}
	raw := kc.call(t, http.MethodGet, realm+"/clients?clientId=gameplane", nil, http.StatusOK)
	if json.Unmarshal(raw, &clients) != nil || len(clients) != 1 {
		t.Fatalf("Keycloak client lookup: %s", raw)
	}
	kc.call(t, http.MethodPost, realm+"/clients/"+clients[0].ID+"/protocol-mappers/models", map[string]any{
		"name": "groups", "protocol": "openid-connect", "protocolMapper": "oidc-group-membership-mapper",
		"config": map[string]string{"claim.name": "groups", "full.path": "false", "id.token.claim": "true"},
	}, http.StatusCreated)
	kc.call(t, http.MethodPost, realm+"/groups", map[string]any{"name": "gameplane-ops"}, http.StatusCreated)
	kc.call(t, http.MethodPost, realm+"/users", map[string]any{
		"username": username, "email": email, "emailVerified": true, "firstName": "E2E", "lastName": "User", "enabled": true,
		"groups":      []string{"gameplane-ops"},
		"credentials": []any{map[string]any{"type": "password", "value": password, "temporary": false}},
	}, http.StatusCreated)
	var secret struct {
		Value string `json:"value"`
	}
	raw = kc.call(t, http.MethodGet, realm+"/clients/"+clients[0].ID+"/client-secret", nil, http.StatusOK)
	if json.Unmarshal(raw, &secret) != nil || secret.Value == "" {
		t.Fatal("Keycloak client has no secret")
	}
	return secret.Value
}

var featureAccessFormAction = regexp.MustCompile(`id="kc-form-login"[^>]*action="([^"]+)"`)

// signIn walks the browser flow: panel, Keycloak's form, panel callback.
func (kc *featureAccessKC) signIn(t *testing.T, apiBase, externalURL, username, password string) oidcPanelUser {
	t.Helper()
	panel := &http.Client{Jar: newInsecureCookieJar(), Timeout: 30 * time.Second, CheckRedirect: oidcNoRedirect}
	local := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("Keycloak URL: %v", err)
		}
		return kc.base + u.RequestURI()
	}
	start, body := featureAccessSend(t, panel, http.MethodGet, apiBase+"/auth/oidc/keycloak/start", "", nil)
	if start.StatusCode != http.StatusFound {
		t.Fatalf("panel start: %d %s", start.StatusCode, body)
	}
	page, body := featureAccessSend(t, kc.http, http.MethodGet, local(start.Header.Get("Location")), "", nil)
	action := featureAccessFormAction.FindSubmatch(body)
	if page.StatusCode != http.StatusOK || action == nil {
		t.Fatalf("Keycloak login page: %d", page.StatusCode)
	}
	form := url.Values{"username": {username}, "password": {password}}
	posted, _ := featureAccessSend(t, kc.http, http.MethodPost, local(html.UnescapeString(string(action[1]))), form.Encode(),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"})
	callback, err := url.Parse(posted.Header.Get("Location"))
	if err != nil || !strings.HasPrefix(callback.String(), externalURL+"/auth/oidc/keycloak/callback?") {
		t.Fatalf("Keycloak did not redirect back: %d", posted.StatusCode)
	}
	done, body := featureAccessSend(t, panel, http.MethodGet, apiBase+"/auth/oidc/keycloak/callback?"+callback.RawQuery, "", nil)
	if done.StatusCode != http.StatusFound {
		t.Fatalf("panel callback: %d %s", done.StatusCode, body)
	}
	return oidcCurrentUser(t, panel, apiBase)
}
