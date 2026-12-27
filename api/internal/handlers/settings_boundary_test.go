package handlers

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	kubefake "k8s.io/client-go/kubernetes/fake"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/db"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/telemetry"
)

const opsWebhookBody = `{"kind":"webhook","url":"https://ops.example/replacement"}`

func requireSettingsDenied(t *testing.T, h http.Handler, method, path, body string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("%s %s = %d, want 403: %s", method, path, w.Code, w.Body)
	}
}

func TestSettingsRejectIncompleteRuntimeBeforeVaultLookup(t *testing.T) {
	store, k := newTestStore(t), fakeKubeClient()
	admin := workloadTestActor(t, store, "panel-admin", "admin")
	reg := settingsRuntime(store, k).Registry
	r := chi.NewRouter()
	MountConfig(r, store, nil, false, "", nil)
	MountTelemetry(r, store, TelemetrySettings{})
	MountRegistryShare(r, k, notifNS)
	MountRegistrySecrets(r, k, notifNS)
	MountNotifications(r, notify.New(store, k, notifNS), k, notifNS)
	MountAuthProviderSecrets(r, k, notifNS)
	for name, rt := range map[string]*access.Runtime{
		"absent": nil, "no registry": {Store: store}, "no store": {Registry: reg},
		"no database": {Registry: reg, Store: &db.Store{}},
	} {
		t.Run(name, func(t *testing.T) {
			h := testRuntimeSession(rt, admin)(r)
			requireSettingsDenied(t, h, "GET", "/admin/config", "")
			requireSettingsDenied(t, h, "PUT", "/admin/config/general", `{"instanceName":"wrong","defaultNamespace":"games"}`)
			requireSettingsDenied(t, h, "GET", "/admin/telemetry", "")
			requireSettingsDenied(t, h, "GET", "/admin/registries/curseforge/share", "")
			requireSettingsDenied(t, h, "PUT", "/admin/notifications/sinks/ops/secret", opsWebhookBody)
			requireSettingsDenied(t, h, "PUT", "/admin/registries/steam/secret", `{"apiKey":"private"}`)
			requireSettingsDenied(t, h, "PUT", "/admin/auth/providers/corp/secret", secretCorp)
		})
	}
	if len(k.Typed.(*kubefake.Clientset).Actions()) != 0 {
		t.Fatal("unauthorized settings request reached the vault")
	}
}

func TestSettingsRejectCrossInstallationDependencies(t *testing.T) {
	store, other := newTestStore(t), newTestStore(t)
	k, otherK := fakeKubeClient(), fakeKubeClient()
	admin := workloadTestActor(t, store, "panel-admin", "admin")
	otherAdmin := workloadTestActor(t, other, "panel-admin", "admin")
	if admin.ID != otherAdmin.ID {
		t.Fatal("expected overlapping actor IDs")
	}
	session := testRuntimeSession(settingsRuntime(store, k), admin)
	r := chi.NewRouter()
	MountConfig(r, other, nil, false, "", nil)
	MountTelemetry(r, other, TelemetrySettings{})
	requireSettingsDenied(t, session(r), "GET", "/admin/config", "")
	requireSettingsDenied(t, session(r), "PUT", "/admin/config/general", `{"instanceName":"wrong","defaultNamespace":"games"}`)
	requireSettingsDenied(t, session(r), "GET", "/admin/telemetry", "")
	r = chi.NewRouter()
	MountTelemetry(r, store, TelemetrySettings{Deps: telemetry.Deps{Store: other}})
	requireSettingsDenied(t, session(r), "GET", "/admin/telemetry", "")
	for i, n := range []*notify.Notifier{nil, notify.New(other, k, notifNS), notify.New(store, otherK, notifNS), notify.New(store, k, "other")} {
		r = chi.NewRouter()
		MountNotifications(r, n, k, notifNS)
		h := session(r)
		requireSettingsDenied(t, h, "PUT", "/admin/notifications/sinks/ops/secret", opsWebhookBody)
		if w := doNotifTest(t, h, "ops", "10.10.31."+strconv.Itoa(i+1)); w.Code != http.StatusForbidden {
			t.Fatalf("mismatched notifier %d test = %d: %s", i, w.Code, w.Body)
		}
	}
	if len(k.Typed.(*kubefake.Clientset).Actions()) != 0 || len(otherK.Typed.(*kubefake.Clientset).Actions()) != 0 {
		t.Fatal("cross-installation request reached the vault")
	}
}
