package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
)

func credentialRuntimeFixture(t *testing.T, store *db.Store, home *kube.Client) func(http.Handler) http.Handler {
	t.Helper()
	admin := &auth.User{ID: seedUser(t, store, "vault-admin", "admin", "")}
	bindAccountActor(t, store, admin, "admin")
	if admin.ID != auth.UserFromContext(settingsAdminContext(t.Context())).ID {
		t.Fatal("credential fixture and request actor differ")
	}
	seedRole(t, store, "vault-operator", "config:modRegistries:read", "config:modRegistries:manage",
		"config:modRegistries:replaceCredential", "config:modRegistries:removeCredential", "config:auth:read", "config:manage")
	operator := &auth.User{ID: seedUser(t, store, "vault-operator", "vault-operator", "")}
	bindAccountActor(t, store, operator, "vault-operator")
	if operator.ID != testOperatorUser().ID {
		t.Fatal("credential fixture and request operator differ")
	}
	reg := kube.NewRegistry("local")
	reg.SetManagement(home)
	rt := &access.Runtime{Registry: reg, Store: store}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(access.WithRuntime(req.Context(), rt)))
		})
	}
}

const credentialTestNS = "separate-credential-vault"

type credentialFixture struct {
	store  *db.Store
	home   *kube.Client
	router chi.Router
}

func newCredentialFixture(t *testing.T) credentialFixture {
	t.Helper()
	store, home, _, _ := standaloneHandlerStore(t)
	r := chi.NewRouter()
	r.Use(credentialRuntimeFixture(t, store, home))
	MountConfigWithTelemetry(r, store, nil, false, "", nil, TelemetrySettings{}, credentialTestNS)
	MountNotifications(r, notify.New(store, home, credentialTestNS), home, credentialTestNS)
	MountRegistrySecrets(r, home, credentialTestNS)
	MountRegistryShare(r, home, credentialTestNS)
	MountAuthProviderSecrets(r, home, credentialTestNS)
	return credentialFixture{store, home, r}
}

func (f credentialFixture) request(t *testing.T, method, path, body string, headers http.Header, want int) *httptest.ResponseRecorder {
	t.Helper()
	// Standalone credentials and settings use the same single-connection
	// SQLite pool. A nested credential read during a config tx would stall.
	ctx, cancel := context.WithTimeout(settingsAdminContext(t.Context()), 10*time.Second)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	for k, values := range headers {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	rec := httptest.NewRecorder()
	f.router.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, rec.Code, want, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "sensitive") {
		t.Fatal("response included a credential")
	}
	return rec
}

const (
	authCorp   = `{"kind":"oidc","name":"corp","issuer":"https://corp.example","clientID":"corp-id","enabled":true}`
	secretCorp = `{"kind":"oidc","issuer":"https://corp.example","clientID":"corp-id","clientSecret":"sensitive"}`
	localOnly  = `{"providers":[{"name":"local","kind":"local","enabled":true}]}`
)

func authWithProvider(row string) string {
	return strings.TrimSuffix(localOnly, "]}") + "," + row + "]}"
}

func TestCredentialCleanupRemovesOnlyThePreviouslyReviewedSecret(t *testing.T) {
	for _, tc := range []struct{ section, key, route, secret, settings, empty string }{
		{"notifications", "ops", "/admin/notifications/sinks/ops/secret", `{"kind":"webhook","url":"https://hooks.example/sensitive"}`,
			`{"sinks":[{"name":"ops","kind":"webhook","configRef":"gameplane-notify-ops"}]}`, `{"sinks":[]}`},
		{"auth", "corp", "/admin/auth/providers/corp/secret", secretCorp, authWithProvider(authCorp), localOnly},
		{"modRegistries", "steam", "/admin/registries/steam/secret", `{"apiKey":"sensitive"}`, `{"registries":[{"provider":"steam"}]}`, `{"registries":[]}`},
	} {
		t.Run(tc.section, func(t *testing.T) {
			f := newCredentialFixture(t)
			createOnly := http.Header{"If-None-Match": {"*"}}
			add := func() string {
				t.Helper()
				resp := f.request(t, "PUT", tc.route, tc.secret, createOnly, 200)
				version := resp.Header().Get("ETag")
				if len(version) < 3 || !strings.HasPrefix(version, `"`) || !strings.HasSuffix(version, `"`) {
					t.Fatal("credential creation did not return a quoted version")
				}
				return version
			}
			version := add()
			f.request(t, "PUT", tc.route, tc.secret, createOnly, 412)
			f.request(t, "PUT", tc.route, tc.secret, http.Header{"If-None-Match": {"*", "*"}}, 412)
			config := "/admin/config/" + tc.section
			save := func() {
				t.Helper()
				f.request(t, "PUT", config, tc.settings, nil, 200)
			}
			remove := func() string {
				t.Helper()
				resp := f.request(t, "PUT", config, tc.empty, nil, 200)
				var body struct{ CleanupVersions map[string]string }
				if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil || len(body.CleanupVersions) != 1 {
					t.Fatalf("wrong cleanup candidates: %v %s", err, resp.Body)
				}
				return body.CleanupVersions[tc.key]
			}
			save()
			if old := remove(); old != version {
				t.Fatalf("cleanup token changed between staging and removal")
			}
			cleanup := tc.route + "?unreferenced=true"
			headers := http.Header{"If-Match": {version}}
			f.request(t, "DELETE", cleanup, "", nil, 412)
			f.request(t, "DELETE", cleanup, "", http.Header{"If-Match": {version, version}}, 412)
			f.request(t, "DELETE", cleanup+"&unreferenced=false", "", headers, 412)
			save()
			f.request(t, "DELETE", cleanup, "", headers, 412)
			if remove() != version {
				t.Fatal("linked credential was removed by an old cleanup")
			}
			f.request(t, "DELETE", cleanup, "", headers, 204)
			next := add()
			if next == version {
				t.Fatal("recreated credential reused the previous version")
			}
			f.request(t, "DELETE", cleanup, "", headers, 412)
			save()
			f.request(t, "PUT", tc.route, tc.secret, nil, 200)
			rotated := remove()
			if rotated == next {
				t.Fatal("credential replacement reused the prior version")
			}
			f.request(t, "DELETE", cleanup, "", http.Header{"If-Match": {next}}, 412)
			f.request(t, "DELETE", cleanup, "", http.Header{"If-Match": {rotated}}, 204)
		})
	}
}

func TestConfigRemovalSkipsMisleadingAndSharedReferences(t *testing.T) {
	f := newCredentialFixture(t)
	for _, key := range []string{"one", "two", "three", "four"} {
		f.request(t, "PUT", "/admin/notifications/sinks/"+key+"/secret", `{"kind":"webhook","url":"https://hooks.example/sensitive"}`, nil, 200)
	}
	cfgPath := "/admin/config/notifications"
	f.request(t, "PUT", cfgPath, `{"sinks":[
		{"name":"one","kind":"webhook","configRef":"gameplane-notify-one"},
		{"name":"two","kind":"webhook","configRef":"external"},
		{"name":"three","kind":"webhook","configRef":"gameplane-notify-three"},
		{"name":"alias","kind":"webhook","configRef":"gameplane-notify-three"},
		{"name":"four","kind":"webhook","configRef":"gameplane-notify-four"}
	]}`, nil, 200)
	resp := f.request(t, "PUT", cfgPath, `{"sinks":[{"name":"alias","kind":"webhook","configRef":"gameplane-notify-four"}]}`, nil, 200)
	var result struct{ CleanupVersions map[string]string }
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil || len(result.CleanupVersions) != 1 || result.CleanupVersions["one"] == "" {
		t.Fatalf("expected one cleanup only: %v %s", err, resp.Body)
	}
}

func TestOIDCRecipientBindingsSurviveRetirementAndNameReuse(t *testing.T) {
	f := newCredentialFixture(t)
	const path = "/admin/config/auth"
	const secret = "/admin/auth/providers/corp/secret"
	// An existing install has config and a credential before the private
	// binding row is introduced. Seed it on the first edit, even a removal.
	if err := f.store.SetConfigValue(t.Context(), "auth", authWithProvider(authCorp)); err != nil {
		t.Fatal(err)
	}
	f.request(t, "PUT", secret, `{"clientSecret":"sensitive"}`, nil, 200)
	changedIssuer := strings.Replace(authCorp, "corp.example", "evil.example", 1)
	changedClient := strings.Replace(authCorp, "corp-id", "foreign-id", 1)
	alias := strings.Replace(changedClient, `"name":"corp"`, `"name":"other","configRef":"gameplane-auth-corp"`, 1)
	for _, body := range []string{changedIssuer, changedClient, alias, authCorp + "," + alias, strings.Replace(changedIssuer, `"kind":"oidc"`, `"configRef":"other","kind":"oidc"`, 1)} {
		f.request(t, "PUT", path, authWithProvider(body), nil, 409)
	}
	f.request(t, "PUT", path, localOnly, nil, 200)
	for _, body := range []string{changedIssuer, changedClient, alias} {
		f.request(t, "PUT", path, authWithProvider(body), nil, 409)
	}
	f.request(t, "PUT", secret, strings.Replace(secretCorp, "corp.example", "evil.example", 1), nil, 409)
	f.request(t, "PUT", path, authWithProvider(authCorp), nil, 200)
	f.request(t, "PUT", secret, `{"clientSecret":"sensitive-rotation"}`, nil, 200)
	other := strings.Replace(changedIssuer, `"name":"corp"`, `"name":"other"`, 1)
	f.request(t, "PUT", "/admin/auth/providers/other/secret", strings.Replace(secretCorp, "corp.example", "evil.example", 1), http.Header{"If-None-Match": {"*"}}, 200)
	f.request(t, "PUT", path, authWithProvider(authCorp+","+other), nil, 200)
	f.request(t, "PUT", path, authWithProvider(other), nil, 200)
	get := f.request(t, "GET", "/admin/config", "", nil, 200)
	if strings.Contains(get.Body.String(), "authCredentialBindings") || strings.Contains(get.Body.String(), "corp.example") {
		t.Fatalf("retired provider state exposed: %s", get.Body)
	}
	if raw, ok, err := f.store.ConfigValue(t.Context(), "authCredentialBindings"); err != nil || !ok || strings.Contains(raw, "sensitive") || strings.Contains(raw, "corp.example") {
		t.Fatalf("missing or unredacted private history: %v", err)
	}
}

func TestOIDCLegacyOrphansAndStagedBindings(t *testing.T) {
	f := newCredentialFixture(t)
	const path = "/admin/config/auth"
	const secret = "/admin/auth/providers/corp/secret"
	orphan := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "gameplane-auth-corp", Labels: map[string]string{auth.ProviderSecretLabel: "true", ManagedByLabel: managedByValue}}, StringData: map[string]string{"clientSecret": "sensitive-old"}}
	if _, err := f.home.Secrets(credentialTestNS).Create(t.Context(), orphan, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	f.request(t, "PUT", path, authWithProvider(authCorp), nil, 409)
	f.request(t, "PUT", secret, secretCorp, http.Header{"If-None-Match": {"*"}}, 412)
	f.request(t, "PUT", secret, secretCorp, nil, 200)
	f.request(t, "PUT", path, authWithProvider(strings.Replace(authCorp, "corp-id", "other", 1)), nil, 409)
	f.request(t, "PUT", path, authWithProvider(authCorp), nil, 200)
	legacy := strings.Replace(authCorp, `"name":"corp"`, `"name":"fresh"`, 1)
	f.request(t, "PUT", "/admin/auth/providers/fresh/secret", `{"clientSecret":"sensitive"}`, nil, 200)
	f.request(t, "PUT", path, authWithProvider(legacy), nil, 200)
}

func TestCredentialEditsRequireTheReferencedProvider(t *testing.T) {
	f := newCredentialFixture(t)
	for _, tc := range []struct{ section, route, secret, external, alias string }{
		{"auth", "/admin/auth/providers/corp/secret", secretCorp,
			authWithProvider(strings.Replace(authCorp, `"kind"`, `"configRef":"custom","kind"`, 1)),
			authWithProvider(strings.Replace(authCorp, `"name":"corp"`, `"name":"alias","configRef":"gameplane-auth-corp"`, 1))},
		{"modRegistries", "/admin/registries/curseforge/secret", `{"apiKey":"sensitive"}`,
			`{"registries":[{"provider":"curseforge","configRef":"custom"}]}`, `{"registries":[{"provider":"steam","configRef":"gameplane-modreg-curseforge"}]}`},
	} {
		f.request(t, "PUT", tc.route, tc.secret, nil, 200)
		for _, config := range []string{tc.external, tc.alias} {
			if err := f.store.SetConfigValue(t.Context(), tc.section, config); err != nil {
				t.Fatal(err)
			}
			f.request(t, "PUT", tc.route, tc.secret, nil, 409)
			f.request(t, "DELETE", tc.route, "", nil, 409)
			if tc.section == "modRegistries" {
				f.request(t, "PUT", "/admin/registries/curseforge/share", `{"share":true}`, nil, 409)
			}
		}
	}
}

func TestProviderStateCannotBeAlteredThroughPrivateRows(t *testing.T) {
	f := newCredentialFixture(t)
	for _, key := range []string{"authCredentialBindings", "modRegistryCredentialBindings"} {
		rr := doWithUser(t, f.router, "PUT", "/admin/config/"+key, map[string]any{}, auth.UserFromContext(settingsAdminContext(t.Context())))
		if rr.Code < 400 {
			t.Fatalf("public override of %s returned %d", key, rr.Code)
		}
	}
	f.request(t, "PUT", "/admin/config/modRegistries", `{"registries":[{"provider":"steam","configRef":"external-token"}]}`, nil, 200)
	f.request(t, "PUT", "/admin/config/modRegistries", `{"registries":[]}`, nil, 200)
	f.request(t, "PUT", "/admin/config/modRegistries", `{"registries":[{"provider":"nexus","configRef":"external-token"}]}`, nil, 403)
	get := f.request(t, "GET", "/admin/config", "", nil, 200)
	if strings.Contains(get.Body.String(), "external-token") || strings.Contains(get.Body.String(), "modRegistryCredentialBindings") {
		t.Fatalf("retired registry reference exposed: %s", get.Body)
	}
	// Missing private history is valid on upgrade. Corrupt private history
	// must stay untouched, not be treated as a first installation.
	if err := f.store.SetConfigValue(t.Context(), "authCredentialBindings", "{}"); err != nil {
		t.Fatal(err)
	}
	f.request(t, "PUT", "/admin/config/auth", authWithProvider(authCorp), nil, 409)
	f.request(t, "PUT", "/admin/auth/providers/corp/secret", secretCorp, nil, 409)
}

func TestProviderCredentialsRespectSectionPermissions(t *testing.T) {
	f := newCredentialFixture(t)
	const endpoint = "/admin/registries/steam/secret"
	actor := testOperatorUser()
	perms := actor.Perms["local"]["*"]
	perms["config:modRegistries:read"] = struct{}{}
	perms["config:modRegistries:replaceCredential"] = struct{}{}
	perms["config:auth:read"] = struct{}{}
	write := func(method, path string, body any, want int) {
		t.Helper()
		got := doWithUser(t, f.router, method, path, body, actor)
		if got.Code != want {
			t.Fatalf("%s %s = %d, want %d", method, path, got.Code, want)
		}
	}
	key := map[string]string{"apiKey": "sensitive"}
	write("PUT", endpoint, key, 409)
	f.request(t, "PUT", "/admin/config/modRegistries", `{"registries":[{"provider":"steam"}]}`, nil, 200)
	write("PUT", endpoint, key, 200)
	write("DELETE", endpoint, nil, 403)
	perms["config:modRegistries:removeCredential"] = struct{}{}
	delete(perms, "config:modRegistries:read")
	write("DELETE", endpoint, nil, 403)
	perms["config:modRegistries:read"] = struct{}{}
	write("DELETE", endpoint, nil, 204)
	perms["config:manage"] = struct{}{}
	write("PUT", "/admin/auth/providers/corp/secret", map[string]string{"clientSecret": "sensitive"}, 403)
	write("DELETE", "/admin/auth/providers/corp/secret", nil, 403)
}
