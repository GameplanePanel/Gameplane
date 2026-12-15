package auth

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/GameplanePanel/gameplane/api/internal/db"
)

func seedConfigRow(t *testing.T, s *db.Store, key, blob string) {
	t.Helper()
	seedConfigRowContext(t.Context(), t, s, key, blob)
}

func seedConfigRowContext(ctx context.Context, t *testing.T, s *db.Store, key, blob string) {
	t.Helper()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO config(key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, blob, db.NowTimestamp())
	if err != nil {
		t.Fatalf("seed config %s: %v", key, err)
	}
}

func seedExternalURL(t *testing.T, s *db.Store) {
	t.Helper()
	seedConfigRow(t, s, "general",
		`{"instanceName":"t","externalURL":"https://gameplane.example","defaultNamespace":"games"}`)
}

func providerRow(name, issuer string, enabled bool) string {
	return fmt.Sprintf(
		`{"name":%q,"kind":"oidc","enabled":%t,"issuer":%q,"clientID":"gameplane"}`,
		name, enabled, issuer)
}

func authRow(entries ...string) string {
	return `{"providers":[{"name":"local","kind":"local","enabled":true},` +
		strings.Join(entries, ",") + `]}`
}

func staticSecrets(m map[string]map[string][]byte) SecretReader {
	return func(_ context.Context, name string) (map[string][]byte, error) {
		data, ok := m[name]
		if !ok {
			return nil, errors.New("secret not found: " + name)
		}
		return data, nil
	}
}

func secretFor(name string) map[string]map[string][]byte {
	return map[string]map[string][]byte{
		"gameplane-auth-" + name: {"clientSecret": []byte("s3cret")},
	}
}

func TestRegistry_DefaultsWithoutRow(t *testing.T) {
	s := newAuthDB(t)
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	if !reg.LocalEnabled(context.Background()) {
		t.Fatal("missing auth row must mean local login enabled")
	}
	enabled := reg.Enabled(context.Background())
	if len(enabled) != 1 || enabled[0].Kind != "local" {
		t.Fatalf("enabled = %+v, want just local", enabled)
	}
}

func TestRegistryMalformedPolicyDeniesLocalAndOIDC(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	idp := newFakeIDP(t, "gameplane")
	idp.nonce = "helm-after-config-change"
	helm, err := NewOIDCWithPolicy(ctx, idp.issuer(), "gameplane", "secret", "https://panel.example/callback", nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(store, staticSecrets(secretFor("corp")), helm, "", nil)
	sessions := NewSessionStore(store)
	for _, row := range []string{
		`{not json`, `null`, `{}`, `{"providers":null}`, `{"providers":[{}]}`,
		`{"providers":[{"kind":"local","enabled":false,"Enabled":true}]}`,
		`{"providers":[{"kind":"local","enabled":true}],"helmOverride":{"roleRules":true}}`,
	} {
		seedConfigRow(t, store, "auth", row)
		if reg.LocalEnabled(ctx) || len(reg.Enabled(ctx)) != 0 {
			t.Fatal("malformed policy exposed a sign-in method")
		}
		if _, err := reg.HelmRoleOverrides(ctx); err == nil {
			t.Fatal("malformed policy dropped the Helm restrictions")
		}
		for _, name := range []string{HelmProviderName, "corp"} {
			if client, err := reg.OIDCFor(ctx, name); client != nil || err == nil {
				t.Fatalf("malformed policy resolved %q", name)
			}
		}
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, "POST", "/auth/login", nil)
		NewLocal(store).HandleLogin(sessions, reg).ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("local login under malformed policy = %d", rec.Code)
		}
	}
	if rec := callbackViaIDP(t, helm, sessions, idp.nonce); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("in-flight Helm callback status = %d", rec.Code)
	}
	var created bool
	if err := store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users) OR EXISTS(SELECT 1 FROM sessions)").Scan(&created); err != nil || created {
		t.Fatalf("malformed policy created an account or session: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if reg.LocalEnabled(ctx) || len(reg.Enabled(ctx)) != 0 {
		t.Fatal("failed configuration read restored local login")
	}
	if _, err := reg.HelmRoleOverrides(ctx); err == nil {
		t.Fatal("failed configuration read dropped Helm restrictions")
	}
}

func TestRegistryHelmOnlyPolicyDoesNotEnableLocal(t *testing.T) {
	store := newAuthDB(t)
	ctx := t.Context()
	helm := &OIDC{}
	reg := NewRegistry(store, nil, helm, "", nil)
	withoutHelm := NewRegistry(store, nil, nil, "", nil)
	for _, row := range []string{`{"providers":[]}`, `{"helmOverride":{"defaultRole":"deny"}}`} {
		seedConfigRow(t, store, "auth", row)
		if methods := reg.Enabled(ctx); len(methods) != 1 || methods[0].Name != HelmProviderName || reg.LocalEnabled(ctx) {
			t.Fatal("valid Helm-only policy lost Helm or enabled local")
		}
		if client, err := reg.OIDCFor(ctx, HelmProviderName); client != helm || err != nil {
			t.Fatalf("valid Helm provider unavailable: %v", err)
		}
		if withoutHelm.LocalEnabled(ctx) || len(withoutHelm.Enabled(ctx)) != 0 {
			t.Fatal("missing Helm issuer restored local login")
		}
	}
	seedConfigRow(t, store, "auth", `{"providers":[{"kind":"oidc","name":"corp","enabled":true,"issuer":"https://example.test","clientID":"panel"}]}`)
	if !withoutHelm.LocalEnabled(ctx) {
		t.Fatal("legacy non-empty list without local lost the implicit login method")
	}
}

func TestRegistry_LocalDisabled(t *testing.T) {
	s := newAuthDB(t)
	seedConfigRow(t, s, "auth", `{"providers":[{"name":"local","kind":"local","enabled":false}]}`)
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	if reg.LocalEnabled(context.Background()) {
		t.Fatal("local disabled in the row must gate local login")
	}
}

// A config save must be visible on the next resolve without a restart —
// the whole point of the registry.
func TestRegistry_PicksUpConfigChangesLive(t *testing.T) {
	s := newAuthDB(t)
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	ctx := context.Background()

	if got := len(reg.Enabled(ctx)); got != 1 {
		t.Fatalf("initial enabled = %d, want 1 (local)", got)
	}
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true)))
	enabled := reg.Enabled(ctx)
	if len(enabled) != 2 {
		t.Fatalf("after save enabled = %+v, want local + corp", enabled)
	}
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), false)))
	if got := len(reg.Enabled(ctx)); got != 1 {
		t.Fatalf("after disable enabled = %d, want 1", got)
	}
}

func TestRegistry_OIDCForBuildsAndCaches(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true)))
	reg := NewRegistry(s, staticSecrets(secretFor("corp")), nil, "", nil)
	ctx := context.Background()

	o, err := reg.OIDCFor(ctx, "corp")
	if err != nil {
		t.Fatalf("OIDCFor: %v", err)
	}
	if o == nil || o.db == nil {
		t.Fatal("built OIDC must have the store attached for account linking")
	}
	hits := idp.discoveryHits.Load()
	// Second resolve with an unchanged row must come from the cache — no
	// new discovery round-trip.
	if _, err := reg.OIDCFor(ctx, "corp"); err != nil {
		t.Fatalf("cached OIDCFor: %v", err)
	}
	if idp.discoveryHits.Load() != hits {
		t.Fatalf("cached resolve re-ran discovery (%d → %d hits)", hits, idp.discoveryHits.Load())
	}
	// A row change (any change — reordering counts) invalidates the cache.
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true), providerRow("other", idp.issuer(), false)))
	if _, err := reg.OIDCFor(ctx, "corp"); err != nil {
		t.Fatalf("post-change OIDCFor: %v", err)
	}
	if idp.discoveryHits.Load() == hits {
		t.Fatal("config change must rebuild the provider")
	}
}

func TestRegistry_UnknownDisabledLocal(t *testing.T) {
	s := newAuthDB(t)
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("off", idp.issuer(), false)))
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	ctx := context.Background()
	for _, name := range []string{"ghost", "off", "local"} {
		if _, err := reg.OIDCFor(ctx, name); !errors.Is(err, ErrUnknownProvider) {
			t.Fatalf("OIDCFor(%q) = %v, want ErrUnknownProvider", name, err)
		}
	}
}

func TestRegistryRejectsAmbiguousOrIncompleteProviders(t *testing.T) {
	store := newAuthDB(t)
	seedExternalURL(t, store)
	idp := newFakeIDP(t, "gameplane")
	valid := providerRow("corp", idp.issuer(), true)
	reg := NewRegistry(store, staticSecrets(secretFor("corp")), nil, "", nil)
	for _, row := range []string{
		authRow(providerRow("corp", "", true)),
		authRow(strings.Replace(valid, "gameplane", " ", 1)),
		authRow(strings.Replace(valid, "oidc", "unknown", 1)),
		authRow(valid, valid),
	} {
		seedConfigRow(t, store, "auth", row)
		if client, err := reg.OIDCFor(t.Context(), "corp"); client != nil || !errors.Is(err, ErrUnknownProvider) {
			t.Fatalf("incomplete provider resolved: %v", err)
		}
	}
	seedConfigRow(t, store, "auth", authRow(valid))
	if client, err := NewRegistry(store, nil, nil, "", nil).OIDCFor(t.Context(), "corp"); client != nil || err == nil {
		t.Fatalf("missing Secret reader: %v", err)
	}
	if idp.discoveryHits.Load() != 0 {
		t.Fatal("invalid recipient reached issuer discovery")
	}
}

func TestRegistryChecksStagedSecretRecipientBeforeUsingCachedClient(t *testing.T) {
	store := newAuthDB(t)
	seedExternalURL(t, store)
	idp := newFakeIDP(t, "gameplane")
	issuer := idp.issuer()
	seedConfigRow(t, store, "auth", authRow(providerRow("corp", issuer, true)))
	secrets := secretFor("corp")
	data := secrets["gameplane-auth-corp"]
	reg := NewRegistry(store, staticSecrets(secrets), nil, "", nil)
	legacy, err := reg.OIDCFor(t.Context(), "corp")
	if err != nil || legacy == nil {
		t.Fatalf("legacy provider: %v", err)
	}
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf(`["oidc",%q,"gameplane"]`, issuer))))
	for _, digest := range []string{
		"", "not-a-digest", strings.ToUpper(want),
		ProviderRecipientSHA256("google", issuer, "gameplane"),
		ProviderRecipientSHA256("oidc", issuer+"/other", "gameplane"),
		ProviderRecipientSHA256("oidc", issuer, "other"),
	} {
		data["authRecipientSHA256"] = []byte(digest)
		if client, err := reg.OIDCFor(t.Context(), "corp"); err == nil || client != nil || strings.Contains(err.Error(), string(data["clientSecret"])) {
			t.Fatal("mismatched staged Secret returned a cached client or exposed a credential")
		}
	}
	data["authRecipientSHA256"] = []byte(want)
	data["clientSecret"] = []byte("rotated")
	if client, err := reg.OIDCFor(t.Context(), "corp"); err != nil || client == legacy || client.oauth.ClientSecret != "rotated" {
		t.Fatalf("matching staged Secret did not rotate: %v", err)
	}
}

func TestRegistryRevalidatesIssuerAndRolePolicyDuringCallback(t *testing.T) {
	store := newAuthDB(t)
	seedExternalURL(t, store)
	idp := newFakeIDP(t, "gameplane")
	idp.nonce = "current-policy"
	idp.groups = []string{"operators"}
	enabled := providerRow("corp", idp.issuer(), true)
	disabled := providerRow("corp", idp.issuer(), false)
	admin := strings.TrimSuffix(enabled, "}") + `,"roleRules":[{"group":"operators","role":"admin"}]}`
	seedConfigRow(t, store, "auth", authRow(admin))
	reg := NewRegistry(store, staticSecrets(secretFor("corp")), nil, "", nil)
	client, err := reg.OIDCFor(t.Context(), "corp")
	if err != nil {
		t.Fatal(err)
	}
	sessions := NewSessionStore(store)
	login := func(status, users, count int) {
		t.Helper()
		rr := callbackViaIDP(t, client, sessions, idp.nonce)
		if rr.Code != status {
			t.Fatalf("stale client login status %d, want %d", rr.Code, status)
		}
		var gotUsers, gotSessions int
		if err := store.DB.QueryRowContext(t.Context(), "SELECT (SELECT COUNT(*) FROM users),(SELECT COUNT(*) FROM sessions)").Scan(&gotUsers, &gotSessions); err != nil || gotUsers != users || gotSessions != count {
			t.Fatalf("users=%d sessions=%d, want %d and %d: %v", gotUsers, gotSessions, users, count, err)
		}
	}
	for _, replacement := range []string{
		disabled, enabled, providerRow("corp", "https://replacement.example", true),
		strings.Replace(admin, "gameplane", "new-client", 1), providerRow("other", idp.issuer(), true),
	} {
		seedConfigRow(t, store, "auth", authRow(replacement))
		login(http.StatusForbidden, 0, 0)
	}
	// The provider can also be disabled after a valid role decision commits
	// but before session issuance obtains the management lock.
	seedConfigRow(t, store, "auth", authRow(admin))
	client.AttachAuditWriteSyncFunc(func(ctx context.Context, _, _, _, _ string, _ int) error {
		seedConfigRowContext(ctx, t, store, "auth", authRow(disabled))
		return nil
	})
	login(http.StatusForbidden, 1, 0)
	client.AttachAuditWriteSyncFunc(nil)
	seedConfigRow(t, store, "auth", authRow(admin, providerRow("other", idp.issuer(), false)))
	login(http.StatusFound, 1, 1)
}

func TestHelmPolicyChangedAfterRoleDecisionRefusesSession(t *testing.T) {
	store := newAuthDB(t)
	idp := newFakeIDP(t, "gameplane")
	idp.nonce = "helm-policy"
	idp.groups = []string{"operators"}
	base := &ProviderPolicy{Rules: []RoleRule{{Group: "operators", Role: "admin"}}}
	client, err := NewOIDCWithPolicy(t.Context(), idp.issuer(), "gameplane", "secret", "https://panel.example/callback", base)
	if err != nil {
		t.Fatal(err)
	}
	_ = NewRegistry(store, nil, client, "", base)
	client.SetProviderName(HelmProviderName)
	client.AttachAuditWriteSyncFunc(func(ctx context.Context, _, _, _, _ string, _ int) error {
		seedConfigRowContext(ctx, t, store, "auth", `{"providers":[{"name":"local","kind":"local","enabled":true}],"helmOverride":{"roleRules":[{"group":"operators","role":"viewer"}]}}`)
		return nil
	})
	if rr := callbackViaIDP(t, client, NewSessionStore(store), idp.nonce); rr.Code != http.StatusForbidden {
		t.Fatalf("old Helm policy issued session with status %d", rr.Code)
	}
	var sessions int
	if err := store.DB.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM sessions").Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("unexpected sessions %d: %v", sessions, err)
	}
	client.AttachAuditWriteSyncFunc(nil)
	if rr := callbackViaIDP(t, client, NewSessionStore(store), idp.nonce); rr.Code != http.StatusFound {
		t.Fatalf("fresh Helm policy status %d", rr.Code)
	}
	var role string
	if err := store.DB.QueryRowContext(t.Context(), "SELECT role FROM users").Scan(&role); err != nil || role != "viewer" {
		t.Fatalf("new Helm policy was not applied: %q %v", role, err)
	}
}

type loginBody struct {
	io.Reader
	beforeRead func()
}

func (b *loginBody) Read(dst []byte) (int, error) {
	if b.beforeRead != nil {
		b.beforeRead()
		b.beforeRead = nil
	}
	return b.Reader.Read(dst)
}

func TestLocalDisabledAfterInitialLoginCheckRefusesSession(t *testing.T) {
	store := newAuthDB(t)
	reg := NewRegistry(store, nil, nil, "", nil)
	seedUser(t, store, "registry-switch", "strong-login-password", "viewer")
	body := &loginBody{
		Reader: strings.NewReader(`{"username":"registry-switch","password":"strong-login-password"}`),
		beforeRead: func() {
			seedConfigRow(t, store, "auth", `{"providers":[{"name":"local","kind":"local","enabled":false}]}`)
		},
	}
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/auth/login", body)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	NewLocal(store).HandleLogin(NewSessionStore(store), reg).ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden || body.beforeRead != nil {
		t.Fatalf("disabled local login status %d", rr.Code)
	}
	var issued bool
	if err := store.DB.QueryRowContext(t.Context(), "SELECT EXISTS(SELECT 1 FROM sessions) OR EXISTS(SELECT 1 FROM users WHERE last_sign_in_at IS NOT NULL)").Scan(&issued); err != nil || issued {
		t.Fatalf("login registered during provider deactivation: %v", err)
	}
}

func TestRegistryCacheTracksProviderCredentialsAndRedirect(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true)))
	secrets := secretFor("corp")
	registries := []*Registry{
		NewRegistry(s, staticSecrets(secrets), nil, "", nil),
		NewRegistry(s, staticSecrets(secrets), nil, "", nil),
	}
	resolve := func(reg *Registry) *OIDC {
		t.Helper()
		o, err := reg.OIDCFor(t.Context(), "corp")
		if err != nil {
			t.Fatal(err)
		}
		return o
	}
	first, second := resolve(registries[0]), resolve(registries[1])
	if resolve(registries[1]) != second {
		t.Fatal("unchanged discovery was rebuilt")
	}
	secrets["gameplane-auth-corp"]["clientSecret"] = []byte("rotated")
	for i, reg := range registries {
		o := resolve(reg)
		if o == first || o == second || o.oauth.ClientSecret != "rotated" {
			t.Fatalf("replica %d used stale credentials", i)
		}
	}
	seedConfigRow(t, s, "general", `{"externalURL":"https://new.example"}`)
	for i, reg := range registries {
		if resolve(reg).oauth.RedirectURL != "https://new.example/auth/oidc/corp/callback" {
			t.Fatalf("replica %d used stale redirect", i)
		}
	}
	delete(secrets, "gameplane-auth-corp")
	if _, err := registries[1].OIDCFor(t.Context(), "corp"); err == nil {
		t.Fatal("removed Secret reused cached issuer")
	}
	seedConfigRow(t, s, "auth", "malformed")
	if registries[0].LocalEnabled(t.Context()) {
		t.Fatal("malformed policy enabled local login")
	}
	if _, err := registries[1].HelmRoleOverrides(t.Context()); err == nil {
		t.Fatal("malformed row removed Helm restrictions")
	}
}

func TestRegistry_BuildErrorBacksOff(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	// An issuer that always 500s: construction fails, and the failure
	// must be remembered instead of re-dialed on the next click.
	var hits atomic.Int32
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(broken.Close)
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", broken.URL, true)))
	reg := NewRegistry(s, staticSecrets(secretFor("corp")), nil, "", nil)
	now := time.Now()
	reg.now = func() time.Time { return now }
	ctx := context.Background()

	if _, err := reg.OIDCFor(ctx, "corp"); err == nil {
		t.Fatal("expected a build error from the broken issuer")
	}
	before := hits.Load()
	if _, err := reg.OIDCFor(ctx, "corp"); err == nil {
		t.Fatal("expected the cached build error")
	}
	if hits.Load() != before {
		t.Fatal("second resolve inside the backoff window must not re-dial the issuer")
	}
	// Past the backoff window the registry tries again.
	reg.now = func() time.Time { return now.Add(errorBackoffTTL + time.Second) }
	if _, err := reg.OIDCFor(ctx, "corp"); err == nil {
		t.Fatal("expected another build error")
	}
	if hits.Load() == before {
		t.Fatal("resolve after the backoff window must re-dial the issuer")
	}
}

func TestRegistry_MissingSecretAndKeys(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true)))

	// No Secret at all.
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	if _, err := reg.OIDCFor(context.Background(), "corp"); err == nil || errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("missing secret: err = %v, want a build error", err)
	}
	// Secret present but without the clientSecret key.
	reg = NewRegistry(s, staticSecrets(map[string]map[string][]byte{
		"gameplane-auth-corp": {"wrong": []byte("x")},
	}), nil, "", nil)
	if _, err := reg.OIDCFor(context.Background(), "corp"); err == nil || !strings.Contains(err.Error(), "clientSecret") {
		t.Fatalf("missing key: err = %v, want clientSecret complaint", err)
	}
}

func TestRegistry_RequiresExternalURL(t *testing.T) {
	s := newAuthDB(t)
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true)))
	reg := NewRegistry(s, staticSecrets(secretFor("corp")), nil, "", nil)
	if _, err := reg.OIDCFor(context.Background(), "corp"); err == nil || !strings.Contains(err.Error(), "External URL") {
		t.Fatalf("err = %v, want the externalURL guidance", err)
	}
}

func TestRegistry_HelmProvider(t *testing.T) {
	s := newAuthDB(t)
	idp := newFakeIDP(t, "gameplane")
	legacy, err := NewOIDC(context.Background(), idp.issuer(), "gameplane", "sec", "https://gameplane.example/auth/oidc/callback")
	if err != nil {
		t.Fatalf("legacy oidc: %v", err)
	}
	reg := NewRegistry(s, staticSecrets(nil), legacy, "Acme SSO", nil)
	ctx := context.Background()

	if legacy.db == nil {
		t.Fatal("NewRegistry must attach the store to the legacy provider")
	}
	o, err := reg.OIDCFor(ctx, HelmProviderName)
	if err != nil || o != legacy {
		t.Fatalf("OIDCFor(helm) = %v, %v — want the legacy instance", o, err)
	}
	var helm *Provider
	for _, p := range reg.Enabled(ctx) {
		if p.Name == HelmProviderName {
			helm = &p
			break
		}
	}
	if helm == nil || helm.Label() != "Acme SSO" || helm.Kind != "oidc" {
		t.Fatalf("helm listing = %+v", helm)
	}

	// Without the flags there is no helm provider.
	none := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	if _, err := none.OIDCFor(ctx, HelmProviderName); err == nil {
		t.Fatal("OIDCFor(helm) without flags must fail")
	}
}

// The redirect URL is derived from externalURL + the provider's route.
func TestRegistry_RedirectURL(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	got, err := reg.redirectURL(context.Background(), "corp")
	if err != nil {
		t.Fatalf("redirectURL: %v", err)
	}
	if got != "https://gameplane.example/auth/oidc/corp/callback" {
		t.Fatalf("redirectURL = %q", got)
	}
}

// Local gating end to end: HandleLogin refuses with a neutral 403 when
// the config disables local, before reading any credentials.
func TestLogin_DisabledByRegistry(t *testing.T) {
	s := newAuthDB(t)
	seedConfigRow(t, s, "auth", `{"providers":[{"name":"local","kind":"local","enabled":false}]}`)
	reg := NewRegistry(s, staticSecrets(nil), nil, "", nil)
	// A username no other test in this package logs in with:
	// LoginUserLimiter is a package singleton keyed by username, and the
	// local_test logins would otherwise have drained "alice"'s bucket by
	// the time this file's tests run.
	seedUser(t, s, "registry-alice", "correct-horse-battery", "admin")

	rr := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"username": "registry-alice", "password": "correct-horse-battery"})
	req := httptest.NewRequestWithContext(context.Background(), "POST", "/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	NewLocal(s).HandleLogin(NewSessionStore(s), reg).ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("code = %d, want 403 with local disabled", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "login method disabled") {
		t.Fatalf("body = %q", rr.Body.String())
	}

	// Re-enabling in the row takes effect on the next request.
	seedConfigRow(t, s, "auth", `{"providers":[{"name":"local","kind":"local","enabled":true}]}`)
	rr = httptest.NewRecorder()
	req = httptest.NewRequestWithContext(context.Background(), "POST", "/login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	NewLocal(s).HandleLogin(NewSessionStore(s), reg).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code = %d after re-enable, want 200 (%s)", rr.Code, rr.Body)
	}
}

// Dashboard-managed OIDC providers audit their role assignments the same
// way the Helm provider does, naming the provider in the audit reason.
func TestRegistry_DashboardProviderAuditsRoleAssignment(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	idp := newFakeIDP(t, "gameplane")
	idp.nonce = "nonce-dash"
	idp.groups = []string{"corp-admins"}
	seedConfigRow(t, s, "auth", authRow(fmt.Sprintf(
		`{"name":"corp","kind":"oidc","enabled":true,"issuer":%q,"clientID":"gameplane","roleMappings":{"admin":["corp-admins"]}}`,
		idp.issuer())))
	reg := NewRegistry(s, staticSecrets(secretFor("corp")), nil, "", nil)
	rec := &auditWriteRecorder{}
	reg.AttachAuditWriteSyncFunc(rec.write)

	o, err := reg.OIDCFor(context.Background(), "corp")
	if err != nil {
		t.Fatalf("OIDCFor: %v", err)
	}
	if rr := callbackViaIDP(t, o, NewSessionStore(s), "nonce-dash"); rr.Code != http.StatusFound {
		t.Fatalf("login: code=%d body=%q", rr.Code, rr.Body)
	}
	if len(rec.reasons) != 1 {
		t.Fatalf("audit events = %d (%v), want 1", len(rec.reasons), rec.reasons)
	}
	if want := "oidc role decision: provider=corp rule=1 group=corp-admins role=admin source=new result=applied"; rec.reasons[0] != want {
		t.Fatalf("audit reason = %q, want %q", rec.reasons[0], want)
	}
}

// Attaching the audit func drops providers built before it, so none keeps
// running without it.
func TestRegistry_AttachAuditWriteSyncFuncRebuildsCachedProviders(t *testing.T) {
	s := newAuthDB(t)
	seedExternalURL(t, s)
	idp := newFakeIDP(t, "gameplane")
	seedConfigRow(t, s, "auth", authRow(providerRow("corp", idp.issuer(), true)))
	reg := NewRegistry(s, staticSecrets(secretFor("corp")), nil, "", nil)
	ctx := context.Background()

	before, err := reg.OIDCFor(ctx, "corp")
	if err != nil {
		t.Fatalf("OIDCFor: %v", err)
	}
	if before.auditWriteSync != nil {
		t.Fatal("no audit func attached yet, provider must have none")
	}
	rec := &auditWriteRecorder{}
	reg.AttachAuditWriteSyncFunc(rec.write)
	after, err := reg.OIDCFor(ctx, "corp")
	if err != nil {
		t.Fatalf("OIDCFor after attach: %v", err)
	}
	if after == before {
		t.Fatal("provider built before the audit func was attached must be rebuilt")
	}
	if after.auditWriteSync == nil {
		t.Fatal("rebuilt provider must carry the audit func")
	}
	if after.providerName != "corp" {
		t.Fatalf("providerName = %q, want corp", after.providerName)
	}
}
