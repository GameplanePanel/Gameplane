package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/access"
	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
	"github.com/GameplanePanel/gameplane/api/internal/telemetry"
)

func settingsDispatchRouter(rt *access.Runtime, k *kube.Client) http.Handler {
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	tel := TelemetrySettings{Dest: telemetry.Destination{Kind: telemetry.KindBundled, URL: "https://telemetry.example/ingest", Host: "telemetry.example"}, Interval: time.Hour}
	MountConfigWithTelemetry(r, rt.Store, nil, false, "private", nil, tel, notifNS)
	MountTelemetry(r, rt.Store, tel)
	MountRegistryShare(r, k, notifNS)
	MountNotifications(r, notify.New(rt.Store, k, notifNS), k, notifNS)
	MountRegistrySecrets(r, k, notifNS)
	MountAuthProviderSecrets(r, k, notifNS)
	return r
}

func TestTelemetryRotationRequiresTheSameViewAsTheReturnedID(t *testing.T) {
	for _, full := range []bool{false, true} {
		read := "config:telemetry:read"
		if full {
			read = "config:read"
		}
		t.Run(read, func(t *testing.T) {
			rt, u, k, _ := inlineTestPlacement(t, read, "config:telemetry:manage")
			router := settingsDispatchRouter(rt, k)
			notice := doWithUser(t, router, "POST", "/admin/telemetry/notice", map[string]string{"action": "keep"}, u)
			if notice.Code != 204 {
				t.Fatalf("notice = %d %s", notice.Code, notice.Body)
			}
			if rr := doWithUser(t, router, "PUT", "/admin/config/telemetry", map[string]bool{"sendMetrics": true, "extended": true}, u); rr.Code != 200 {
				t.Fatalf("consent = %d %s", rr.Code, rr.Body)
			}
			before, err := rt.Store.GetTelemetryState(t.Context())
			if err != nil || before.InstallID == "" {
				t.Fatalf("missing install ID: %v", err)
			}
			const status = "/admin/telemetry"
			view := doWithUser(t, router, "GET", status, nil, u)
			var got telemetryResponse
			if view.Code != 200 || json.Unmarshal(view.Body.Bytes(), &got) != nil || got.Destination.Host == nil || !got.Consent.Extended ||
				(got.InstallID != nil) != full || (string(got.Preview) != "null") != full {
				t.Fatalf("unexpected status or disclosure, status=%d", view.Code)
			}
			reset := doWithUser(t, router, "POST", status+"/install-id", nil, u)
			after, err := rt.Store.GetTelemetryState(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if full {
				if reset.Code != 200 || before.InstallID == after.InstallID || after.InstallID == "" || !strings.Contains(reset.Body.String(), after.InstallID) {
					t.Fatalf("full reader could not rotate ID, status=%d", reset.Code)
				}
			} else if reset.Code != 403 || before.InstallID != after.InstallID || strings.Contains(reset.Body.String(), after.InstallID) {
				t.Fatalf("section-only reader could rotate or see the ID, status=%d", reset.Code)
			}
		})
	}
}

func TestTelemetryRechecksAfterFleetCollection(t *testing.T) {
	ctx := t.Context()
	rt, u, k, _ := inlineTestPlacement(t, "config:read", "config:telemetry:read", "config:telemetry:manage")
	router := chi.NewRouter()
	router.Use(rbac.MiddlewareWithServerAccess(rt, nil))
	MountTelemetry(router, rt.Store, TelemetrySettings{
		Dest: telemetry.Destination{Kind: telemetry.KindBundled, URL: "https://telemetry.example/ingest", Host: "telemetry.example"},
		Deps: telemetry.Deps{Kube: k},
	})
	const status = "/admin/telemetry"
	if rr := doWithUser(t, router, "POST", status+"/install-id", nil, u); rr.Code != 200 {
		t.Fatalf("initial install ID response %d", rr.Code)
	}
	var seen atomic.Bool
	k.Dynamic.(*dynamicfake.FakeDynamicClient).PrependReactor("list", "gameservers", func(ktesting.Action) (bool, runtime.Object, error) {
		seen.Store(true)
		if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager' AND permission='config:read'"); err != nil {
			t.Errorf("revoke full view: %v", err)
		}
		return true, &unstructured.UnstructuredList{}, nil
	})
	rr := doWithUser(t, router, "GET", status, nil, u)
	var got telemetryResponse
	if !seen.Load() || rr.Code != 200 || json.Unmarshal(rr.Body.Bytes(), &got) != nil || got.InstallID != nil || string(got.Preview) != "null" {
		t.Fatalf("live full view was not rechecked, collected=%t response=%d", seen.Load(), rr.Code)
	}
	if reset := doWithUser(t, router, "POST", status+"/install-id", nil, u); reset.Code != 403 {
		t.Fatalf("stale view allowed reset, response=%d", reset.Code)
	}
}

func TestPanelSettingsRequireUnambiguousRequests(t *testing.T) {
	rt, u, k, _ := inlineTestPlacement(t, "config:read", "config:manage")
	router := settingsDispatchRouter(rt, k)
	for _, tc := range []struct {
		path, body string
	}{
		{"telemetry", `{"sendMetrics":true,"SendMetrics":false}`},
		{"telemetry", `{"sendMetrics":true,"extended":null}`},
		{"telemetry", "null"},
		{"general", `{"defaultNamespace":"games","instanceName":"ok","instanceName":"different"}`},
		{"notifications", `{"sinks":[{"name":"a","kind":"discord","kind":"smtp"}]}`},
		{"notifications", `{"sinks":[{"name":"a","kind":"discord","configRef":null}]}`},
		{"modRegistries", `{"registries":[{"provider":"steam","provider":"nexus"}]}`},
		{"modRegistries", `{"registries":[{"provider":"steam","configRef":null}]}`},
	} {
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), "PUT", "/admin/config/"+tc.path, strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 422 {
			t.Fatalf("%s = %d, want 422", tc.path, rec.Code)
		}
	}
	for _, body := range []string{`{"action":"seen","action":"all-off"}`, `{"action":"keep","other":true}`, `{"action":"keep"}{}`} {
		req := httptest.NewRequestWithContext(auth.WithUser(t.Context(), u), "POST", "/admin/telemetry/notice", strings.NewReader(body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Fatalf("notice = %d, want 400", rec.Code)
		}
	}
	if got, err := rt.Store.HasNoticeAck(t.Context(), u.ID); err != nil || got {
		t.Fatalf("malformed notice acknowledged: %t, %v", got, err)
	}
}

func TestSettingsDispatchRechecksAfterReadingBody(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{"PUT", "/admin/config/i18n", `{"defaultLanguage":"en"}`},
		{"PUT", "/admin/config/general", `{"instanceName":"new name","defaultNamespace":"games"}`},
		{"PUT", "/admin/config/auth", localOnly},
		{"PUT", "/admin/config/notifications", `{"sinks":[]}`},
		{"PUT", "/admin/config/modRegistries", `{"registries":[]}`},
		{"PUT", "/admin/config/telemetry", `{"sendMetrics":false,"extended":false}`},
		{"POST", "/admin/telemetry/notice", `{"action":"keep"}`},
		{"PUT", "/admin/notifications/sinks/ops/secret", `{"kind":"webhook","url":"https://ops.example/path"}`},
		{"PUT", "/admin/registries/steam/secret", `{"apiKey":"private"}`},
		{"PUT", "/admin/auth/providers/corp/secret", secretCorp},
	} {
		t.Run(tc.path, func(t *testing.T) {
			ctx := t.Context()
			rt, u, k, _ := inlineTestPlacement(t)
			bindAccountActor(t, rt.Store, u, "admin")
			router := settingsDispatchRouter(rt, k)
			body := &ownerRequestReader{reader: strings.NewReader(tc.body), before: func() {
				if _, err := rt.Store.DB.ExecContext(ctx, "UPDATE users SET session_epoch=session_epoch+1 WHERE id=?", u.ID); err != nil {
					t.Fatal(err)
				}
			}}
			req := httptest.NewRequestWithContext(auth.WithUser(ctx, u), tc.method, tc.path, body)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if body.before != nil || rec.Code != 403 {
				t.Fatalf("stale caller = %d %s", rec.Code, rec.Body)
			}
			if got, err := k.Secrets(notifNS).List(ctx, metav1.ListOptions{}); err != nil || len(got.Items) != 0 {
				t.Fatalf("stale caller changed credentials: %v", err)
			}
		})
	}
}

type settingsReadHook struct {
	kube.SecretStore
	after func(context.Context)
}

func (h settingsReadHook) Get(ctx context.Context, name string, opts metav1.GetOptions) (*corev1.Secret, error) {
	sec, err := h.SecretStore.Get(ctx, name, opts)
	h.after(ctx)
	return sec, err
}

func TestCredentialsRecheckAfterVaultRead(t *testing.T) {
	const route = "/admin/notifications/sinks/ops/"
	for _, tc := range []struct {
		method, path, body string
		swap               bool
	}{
		{"PUT", route + "secret", `{"kind":"webhook","url":"https://other.example/path"}`, false},
		{"PUT", route + "secret", `{"kind":"webhook","url":"https://other.example/path"}`, true},
		{"DELETE", route + "secret", "", false},
		{"DELETE", route + "secret", "", true},
		{"POST", route + "test", "", false},
		{"PUT", "/admin/config/notifications", `{"sinks":[]}`, true},
		{"GET", "/admin/registries/curseforge/share", "", true},
		{"PUT", "/admin/registries/curseforge/share", `{"share":true}`, false},
		{"PUT", "/admin/registries/curseforge/share", `{"share":false}`, true},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			ctx := t.Context()
			rt, u, k, _ := inlineTestPlacement(t, "config:manage", "config:read")
			router := settingsDispatchRouter(rt, k)
			const cfg = `{"sinks":[{"name":"ops","kind":"webhook","configRef":"gameplane-notify-ops"}]}`
			if err := rt.Store.SetConfigValue(ctx, "notifications", cfg); err != nil {
				t.Fatal(err)
			}
			vault := k.Secrets(notifNS)
			sink := notifSinkSecret("gameplane-notify-ops", "")
			sink.Labels[ManagedByLabel] = managedByValue
			for _, secret := range []*corev1.Secret{sink, managedKeySecret()} {
				secret.UID = "unchanged"
				secret.ResourceVersion = "1"
				if _, err := vault.Create(ctx, secret, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			accessed := false
			k.SecretStore = func(string) kube.SecretStore {
				return settingsReadHook{vault, func(ctx context.Context) {
					accessed = true
					if tc.swap {
						rt.Registry.SetManagement(&kube.Client{})
					} else if _, err := rt.Store.DB.ExecContext(ctx, "DELETE FROM role_permissions WHERE role_name='inline-manager'"); err != nil {
						t.Fatal(err)
					}
				}}
			}
			req := httptest.NewRequestWithContext(auth.WithUser(ctx, u), tc.method, tc.path, strings.NewReader(tc.body))
			req.RemoteAddr = "10.13.63.14:50000"
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if !accessed || rec.Code != 403 {
				t.Fatalf("credential read=%t, status=%d %s", accessed, rec.Code, rec.Body)
			}
			got, err := vault.Get(ctx, sink.Name, metav1.GetOptions{})
			if err != nil || got.StringData["url"] != "" {
				t.Fatalf("sink changed: %v", err)
			}
			key, err := vault.Get(ctx, managedKeySecret().Name, metav1.GetOptions{})
			if err != nil || key.Annotations[curseforgeShareAnnotation] != "" {
				t.Fatalf("key sharing changed: %v", err)
			}
			if raw, _, err := rt.Store.ConfigValue(ctx, "notifications"); err != nil || raw != cfg {
				t.Fatalf("config changed: %v", err)
			}
		})
	}
}

func TestNotificationTestRechecksSinkDestination(t *testing.T) {
	ctx := t.Context()
	rt, u, k, _ := inlineTestPlacement(t, "config:notifications:read", "config:notifications:test")
	sink := notifSinkSecret("initial", "")
	vault := k.Secrets(notifNS)
	if _, err := vault.Create(ctx, sink, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := rt.Store.SetConfigValue(ctx, "notifications", `{"sinks":[{"name":"ops","kind":"webhook","configRef":"initial"}]}`); err != nil {
		t.Fatal(err)
	}
	k.SecretStore = func(string) kube.SecretStore {
		return settingsReadHook{vault, func(ctx context.Context) {
			if err := rt.Store.SetConfigValue(ctx, "notifications", `{"sinks":[]}`); err != nil {
				t.Fatal(err)
			}
		}}
	}
	req := httptest.NewRequestWithContext(auth.WithUser(ctx, u), "POST", "/admin/notifications/sinks/ops/test", nil)
	req.RemoteAddr = "10.13.63.15:50000"
	rec := httptest.NewRecorder()
	settingsDispatchRouter(rt, k).ServeHTTP(rec, req)
	if rec.Code != 404 || strings.Contains(rec.Body.String(), "initial") {
		t.Fatalf("removed sink = %d %s", rec.Code, rec.Body)
	}
}
