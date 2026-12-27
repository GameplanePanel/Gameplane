package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/go-chi/chi/v5"
)

func settingsAdminContext(ctx context.Context) context.Context {
	return auth.WithUser(ctx, &auth.User{ID: 1, Perms: map[string]map[string]map[string]struct{}{"*": {"*": {"*": {}}}}})
}

func settingsAdminFixture(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(settingsAdminContext(r.Context())))
	})
}

func settingsRuntime(store *db.Store, home *kube.Client) *access.Runtime {
	reg := kube.NewRegistry("local")
	reg.SetManagement(home)
	return &access.Runtime{Store: store, Registry: reg}
}

func settingsAdminSession(t *testing.T, store *db.Store, home *kube.Client) func(http.Handler) http.Handler {
	t.Helper()
	actor := workloadTestActor(t, store, "settings-admin", "admin")
	return testRuntimeSession(settingsRuntime(store, home), actor)
}

func TestSectionSettingsProjectionAndWrite(t *testing.T) {
	store := newTestStore(t)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(settingsRuntime(store, fakeKubeClient()), nil))
	MountConfig(r, store, nil, false, "private-class", nil)
	actors := make(map[string]*auth.User)
	request := func(keys []string, method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		identity := strings.Join(keys, ",")
		u := actors[identity]
		if u == nil {
			role := "settings-editor-" + strconv.Itoa(len(actors))
			seedRole(t, store, role, keys...)
			u = workloadTestActor(t, store, role, role)
			actors[identity] = u
		}
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	language := []string{"config:i18n:read", "config:i18n:manage"}
	for _, tc := range []struct {
		keys               []string
		method, path, body string
		want               int
	}{
		{language, "PUT", "/admin/config/i18n", `{"defaultLanguage":"en"}`, 200},
		{language, "PUT", "/admin/config/general", `{"defaultNamespace":"games"}`, 403},
		{language, "PUT", "/admin/config/i18n", `{"defaultLanguage":"en","auth":{}}`, 422},
		{[]string{"config:i18n:manage"}, "PUT", "/admin/config/i18n", `{"defaultLanguage":"en"}`, 403},
		{language, "PUT", "/admin/config/installTimeSettings", "{}", 403},
		{[]string{"config:read"}, "PUT", "/admin/config/installTimeSettings", "{}", 403},
		{[]string{"config:manage"}, "PUT", "/admin/config/wat", "{}", 403},
		{[]string{"config:read", "config:manage"}, "PUT", "/admin/config/wat", "{", 400},
		{[]string{"config:read", "config:manage"}, "PUT", "/admin/config/installTimeSettings", "{}", 400},
		{[]string{"config:read", "config:manage"}, "PUT", "/admin/config/auth", "{}", 403},
		{[]string{"config:read", "config:manage"}, "PUT", "/admin/config/wat/extra", "{}", 403},
	} {
		rec := request(tc.keys, tc.method, tc.path, tc.body)
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d: %s", tc.method, tc.path, rec.Code, tc.want, rec.Body)
		}
	}
	got := request(language, "GET", "/admin/config", "")
	if got.Code != 200 || !strings.Contains(got.Body.String(), "defaultLanguage") || strings.Contains(got.Body.String(), "installTimeSettings") || strings.Contains(got.Body.String(), "providers") {
		t.Fatalf("language editor response %d %s", got.Code, got.Body)
	}
	const path = "/admin/config/notifications"
	const initial = `{"sinks":[{"name":"alerts","kind":"slack","enabled":true,"configRef":"gameplane-notify-alerts"}]}`
	write := []string{"config:notifications:read", "config:notifications:manage"}
	replace := append(append([]string{}, write...), "config:notifications:replaceCredential")
	if got := request(write, "PUT", path, initial); got.Code != 403 {
		t.Fatalf("bound secret via ordinary edit: %d", got.Code)
	}
	if got := request(replace, "PUT", path, initial); got.Code != 200 || strings.Contains(got.Body.String(), "gameplane-notify-alerts") {
		t.Fatalf("replace response %d %s", got.Code, got.Body)
	}
	if got := request(write, "GET", "/admin/config", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"credentialReferenceManaged":true`) || strings.Contains(got.Body.String(), "gameplane-notify-alerts") {
		t.Fatalf("managed reference projection %d %s", got.Code, got.Body)
	}
	const projected = `{"sinks":[{"name":"alerts","kind":"slack","enabled":false,"credentialReferenceConfigured":true,"credentialReferenceManaged":true}]}`
	if got := request(write, "PUT", path, projected); got.Code != 200 {
		t.Fatalf("managed reference round trip %d %s", got.Code, got.Body)
	}
	if raw, ok, err := store.ConfigValue(t.Context(), "notifications"); err != nil || !ok || !strings.Contains(raw, "gameplane-notify-alerts") || strings.Contains(raw, "credentialReference") {
		t.Fatalf("persisted projection metadata or lost the managed reference: %s, %v", raw, err)
	}
	if got := request(write, "PUT", path, `{"sinks":[{"name":"alerts","kind":"slack","enabled":false,"credentialReferenceConfigured":true}]}`); got.Code != 200 {
		t.Fatalf("round trip: %d %s", got.Code, got.Body)
	}
	if got := request(write, "PUT", path, `{"sinks":[]}`); got.Code != 403 {
		t.Fatalf("removed bound sink: %d", got.Code)
	}
	if got := request(write, "PUT", path, `{"sinks":[{"name":"alerts","kind":"smtp","configRef":"gameplane-notify-alerts"}]}`); got.Code != 403 {
		t.Fatalf("changed bound kind: %d", got.Code)
	}
	for _, row := range []string{
		`{"name":"alerts","kind":"slack","credentialReferenceConfigured":true,"configref":"other"}`,
		`{"name":"alerts","kind":"slack","credentialReferenceConfigured":true,"kiNd":"smtp","ConfigRef":"other"}`,
		`{"name":"alerts","namE":"other","kind":"slack","configRef":"gameplane-notify-alerts"}`,
	} {
		got := request(write, "PUT", path, `{"sinks":[`+row+`]}`)
		if got.Code != http.StatusUnprocessableEntity {
			t.Fatalf("noncanonical credential keys returned %d: %s", got.Code, got.Body)
		}
	}
	if got := request([]string{"config:modRegistries:read", "config:modRegistries:manage"}, "PUT", "/admin/config/modRegistries",
		`{"registries":[{"provider":"steam","configref":"private-key"}]}`); got.Code != http.StatusUnprocessableEntity {
		t.Fatalf("registry credential alias accepted: %d %s", got.Code, got.Body)
	}
	if got := request(append(write, "config:notifications:removeCredential"), "PUT", path, `{"sinks":[]}`); got.Code != 200 {
		t.Fatalf("remove: %d %s", got.Code, got.Body)
	}
	seedNotifSinks(t, store, strings.Replace(initial, "gameplane-notify-alerts", "custom-webhook", 1))
	if got := request(write, "GET", "/admin/config", ""); got.Code != 200 || !strings.Contains(got.Body.String(), `"credentialReferenceManaged":false`) || strings.Contains(got.Body.String(), "custom-webhook") {
		t.Fatalf("external reference projection %d %s", got.Code, got.Body)
	}
	if got := request(write, "PUT", path, projected); got.Code != 422 {
		t.Fatalf("accepted stale managed reference after external replacement: %d", got.Code)
	}
	if got := request(write, "PUT", path, strings.Replace(projected, `"credentialReferenceManaged":true`, `"credentialReferenceManaged":false`, 1)); got.Code != 200 {
		t.Fatalf("external reference round trip %d %s", got.Code, got.Body)
	}
	if got := request(replace, "PUT", path, initial); got.Code != http.StatusForbidden {
		t.Fatalf("external sink was rebound to a managed name: %d %s", got.Code, got.Body)
	}
	if raw, ok, err := store.ConfigValue(t.Context(), "notifications"); err != nil || !ok || !strings.Contains(raw, "custom-webhook") || strings.Contains(raw, "credentialReference") {
		t.Fatalf("external reference changed: %s, %v", raw, err)
	}
	const alias = `{"name":"other","kind":"slack","configRef":"gameplane-notify-alerts"}`
	const shared = `{"sinks":[` + alias + `,{"name":"alerts","kind":"slack","configRef":"gameplane-notify-alerts"}]}`
	seedNotifSinks(t, store, `{"sinks":[`+alias+`]}`)
	if got := request(replace, "PUT", path, shared); got.Code != http.StatusForbidden {
		t.Fatalf("claimed a managed name already used by another sink: %d %s", got.Code, got.Body)
	}
	seedNotifSinks(t, store, shared)
	got = request(write, "GET", "/admin/config", "")
	if got.Code != http.StatusOK || strings.Count(got.Body.String(), `"credentialReferenceManaged":false`) != 2 || strings.Contains(got.Body.String(), "gameplane-notify-alerts") {
		t.Fatalf("shared reference projected as an exclusive credential: %d %s", got.Code, got.Body)
	}
	const sharedProjected = `{"sinks":[
		{"name":"alerts","kind":"slack","credentialReferenceConfigured":true,"credentialReferenceManaged":false},
		{"name":"other","kind":"slack","credentialReferenceConfigured":true,"credentialReferenceManaged":false}
	]}`
	if got := request(write, "PUT", path, sharedProjected); got.Code != http.StatusOK {
		t.Fatalf("shared reference round trip: %d %s", got.Code, got.Body)
	}
	if got := request(replace, "PUT", path, strings.Replace(sharedProjected, "slack", "smtp", 1)); got.Code != http.StatusForbidden {
		t.Fatalf("changed kind of a shared credential: %d %s", got.Code, got.Body)
	}
}
