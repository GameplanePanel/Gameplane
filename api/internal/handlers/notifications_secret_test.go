package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
	"github.com/GameplanePanel/gameplane/api/internal/rbac"
)

// sinkSecretRouter supplies the same notifier as the delivery-test routes,
// without starting a delivery worker.
func sinkSecretRouter(t *testing.T, secrets ...runtime.Object) (chi.Router, *kube.Client) {
	t.Helper()
	k := &kube.Client{Typed: kubefake.NewClientset(secrets...)}
	assignCreatedSecretIdentity(k)
	return notificationAdminRouter(t, newTestStore(t), k), k
}

func putSinkSecret(t *testing.T, h http.Handler, sink string, body any) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequestWithContext(settingsAdminContext(t.Context()), http.MethodPut, "/admin/notifications/sinks/"+sink+"/secret", bytes.NewReader(b))
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

func TestSinkSecret_CreateWebhook(t *testing.T) {
	r, k := sinkSecretRouter(t)
	rr := putSinkSecret(t, r, "ops-hook", map[string]string{"kind": "webhook", "url": "https://hooks.example.com/x", "authorization": "Bearer tok"})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body)
	}
	var resp struct {
		Name string   `json:"name"`
		Keys []string `json:"keys"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Name != "gameplane-notify-ops-hook" {
		t.Fatalf("name = %q", resp.Name)
	}
	if strings.Contains(rr.Body.String(), "Bearer tok") {
		t.Fatal("response echoed a secret value")
	}
	sec, err := k.Typed.CoreV1().Secrets(notifNS).Get(context.Background(), resp.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if sec.Labels[notify.SinkSecretLabel] != "true" || sec.Labels[ManagedByLabel] != managedByValue {
		t.Fatalf("labels = %v", sec.Labels)
	}
	if sec.StringData["url"] != "https://hooks.example.com/x" || sec.StringData["authorization"] != "Bearer tok" {
		t.Fatalf("data = %v", sec.StringData)
	}
}

func TestSinkSecret_NtfyTokenBecomesBearer(t *testing.T) {
	r, k := sinkSecretRouter(t)
	rr := putSinkSecret(t, r, "alerts", map[string]string{"kind": "ntfy", "url": "https://ntfy.sh/gameplane-alerts", "token": "tk_x"})
	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rr.Code, rr.Body)
	}
	sec, err := k.Typed.CoreV1().Secrets(notifNS).Get(context.Background(), "gameplane-notify-alerts", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if sec.StringData["authorization"] != "Bearer tk_x" {
		t.Fatalf("authorization = %q, want Bearer tk_x", sec.StringData["authorization"])
	}
}

func TestSinkSecret_UpdateReplacesOptionalKeys(t *testing.T) {
	r, k := sinkSecretRouter(t)
	if rr := putSinkSecret(t, r, "hook", map[string]string{"kind": "webhook", "url": "https://a.example", "authorization": "Bearer old"}); rr.Code != http.StatusOK {
		t.Fatalf("first put: %d %s", rr.Code, rr.Body)
	}
	// Re-save without authorization: the full key set is written, so the
	// stale header value must be cleared, not kept.
	if rr := putSinkSecret(t, r, "hook", map[string]string{"kind": "webhook", "url": "https://b.example"}); rr.Code != http.StatusOK {
		t.Fatalf("second put: %d %s", rr.Code, rr.Body)
	}
	sec, err := k.Typed.CoreV1().Secrets(notifNS).Get(context.Background(), "gameplane-notify-hook", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if sec.StringData["url"] != "https://b.example" || sec.StringData["authorization"] != "" {
		t.Fatalf("data = %v", sec.StringData)
	}
}

func TestSinkSecret_ValidationFailures(t *testing.T) {
	r, _ := sinkSecretRouter(t)
	cases := []struct {
		name string
		sink string
		body map[string]string
	}{
		{"unknown kind", "a", map[string]string{"kind": "telegram", "url": "https://x.example"}},
		{"bad url", "a", map[string]string{"kind": "discord", "url": "not-a-url"}},
		{"smtp missing host", "a", map[string]string{"kind": "smtp", "from": "a@b", "to": "c@d"}},
		{"smtp bad tls", "a", map[string]string{"kind": "smtp", "host": "mx", "from": "a@b", "to": "c@d", "tls": "wat"}},
		{"bad sink name", "Not_A_Label", map[string]string{"kind": "discord", "url": "https://x.example"}},
		{"name too long", strings.Repeat("a", 60), map[string]string{"kind": "discord", "url": "https://x.example"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if rr := putSinkSecret(t, r, tc.sink, tc.body); rr.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d body=%s, want 422", rr.Code, rr.Body)
			}
		})
	}
}

func TestSinkSecret_RefusesForeignSecret(t *testing.T) {
	// A same-named Secret without the sink label must not be overwritten.
	foreign := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "gameplane-notify-hook", Namespace: notifNS},
		Data:       map[string][]byte{"something": []byte("else")},
	}
	r, _ := sinkSecretRouter(t, foreign)
	rr := putSinkSecret(t, r, "hook", map[string]string{"kind": "webhook", "url": "https://a.example"})
	if rr.Code != http.StatusConflict {
		t.Fatalf("status = %d body=%s, want 409", rr.Code, rr.Body)
	}
}

func TestNotificationCredentialOnlyRequiresConfiguredSink(t *testing.T) {
	store := newTestStore(t)
	client, k := smtClient()
	assignCreatedSecretIdentity(k)
	r := chi.NewRouter()
	r.Use(rbac.MiddlewareWithServerAccess(settingsRuntime(store, k), nil))
	MountNotifications(r, notify.New(store, k, notifNS), k, notifNS)
	actor := func(role string, operations ...string) *auth.User {
		t.Helper()
		seedRole(t, store, role, append([]string{"config:notifications:read"}, operations...)...)
		return workloadTestActor(t, store, role, role)
	}
	rotator := actor("rotator", "config:notifications:replaceCredential")
	u := rotator
	h := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), u)))
	})
	webhook := map[string]string{"kind": "webhook", "url": "https://new.example"}
	if got := putSinkSecret(t, h, "alerts", webhook); got.Code != http.StatusConflict || len(client.Actions()) != 0 {
		t.Fatalf("credential-only caller staged a new sink: %d", got.Code)
	}
	u = actor("creator", "config:notifications:manage", "config:notifications:replaceCredential")
	if got := putSinkSecret(t, h, "alerts", webhook); got.Code != http.StatusOK {
		t.Fatalf("sink editor could not stage an initial credential: %d", got.Code)
	}
	u = rotator
	seedNotifSinks(t, store, `{"sinks":[{"name":"alerts","kind":"webhook","configRef":"gameplane-notify-alerts"}]}`)
	if got := putSinkSecret(t, h, "alerts", webhook); got.Code != http.StatusOK {
		t.Fatalf("replacement of managed credential refused: %d", got.Code)
	}
	webhook["kind"] = "slack"
	if got := putSinkSecret(t, h, "alerts", webhook); got.Code != http.StatusConflict {
		t.Fatalf("credential kind mismatch accepted: %d", got.Code)
	}
	webhook["kind"] = "webhook"
	u = actor("editor", "config:notifications:manage")
	if got := putSinkSecret(t, h, "alerts", webhook); got.Code != http.StatusForbidden {
		t.Fatalf("sink editor without credential permission replaced a secret: %d", got.Code)
	}
}

func TestSinkSecret_RejectsExternalReferenceBeforeWriting(t *testing.T) {
	store := newTestStore(t)
	seedNotifSinks(t, store, `{"sinks":[{"name":"alerts","kind":"webhook","enabled":true,"configRef":"custom-webhook"}]}`)
	managed := notifSinkSecret("gameplane-notify-alerts", "https://old.example")
	managed.Labels[ManagedByLabel] = managedByValue
	client := kubefake.NewClientset(managed, notifSinkSecret("custom-webhook", "https://current.example"))
	k := &kube.Client{Typed: client}
	r := notificationAdminRouter(t, store, k)
	body := map[string]string{"kind": "webhook", "url": "https://new.example"}
	if got := putSinkSecret(t, r, "alerts", body); got.Code != http.StatusConflict || strings.Contains(got.Body.String(), "custom-webhook") {
		t.Fatalf("external replacement: %d %s", got.Code, got.Body)
	}
	del := func() *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(settingsAdminContext(t.Context()), http.MethodDelete, "/admin/notifications/sinks/alerts/secret", nil)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		return rr
	}
	if got := del(); got.Code != http.StatusConflict || strings.Contains(got.Body.String(), "custom-webhook") {
		t.Fatalf("external deletion: %d %s", got.Code, got.Body)
	}
	if len(client.Actions()) != 0 {
		t.Fatal("an external reference triggered a Kubernetes Secret operation")
	}
	seedNotifSinks(t, store, `{"sinks":[{"name":"alerts","kind":"webhook","enabled":true,"configRef":"gameplane-notify-alerts"}]}`)
	if got := putSinkSecret(t, r, "alerts", body); got.Code != http.StatusOK {
		t.Fatalf("managed replacement: %d %s", got.Code, got.Body)
	}
	seedNotifSinks(t, store, `{"sinks":[]}`)
	if got := del(); got.Code != http.StatusNoContent {
		t.Fatalf("cleanup after sink removal: %d %s", got.Code, got.Body)
	}
}

func TestSinkSecret_DeleteManagedOnly(t *testing.T) {
	managed := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gameplane-notify-mine", Namespace: notifNS, UID: "mine", ResourceVersion: "1",
			Labels: map[string]string{notify.SinkSecretLabel: "true", ManagedByLabel: managedByValue},
		},
	}
	// Labelled for the notifier but created by hand — delete must refuse.
	userOwned := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gameplane-notify-yours", Namespace: notifNS, UID: "yours", ResourceVersion: "1",
			Labels: map[string]string{notify.SinkSecretLabel: "true"},
		},
	}
	r, k := sinkSecretRouter(t, managed, userOwned)

	del := func(sink string) int {
		req := httptest.NewRequestWithContext(settingsAdminContext(t.Context()), http.MethodDelete, "/admin/notifications/sinks/"+sink+"/secret", nil)
		rr := httptest.NewRecorder()
		r.ServeHTTP(rr, req)
		return rr.Code
	}

	if code := del("mine"); code != http.StatusNoContent {
		t.Fatalf("delete managed: %d, want 204", code)
	}
	if _, err := k.Typed.CoreV1().Secrets(notifNS).Get(context.Background(), "gameplane-notify-mine", metav1.GetOptions{}); err == nil {
		t.Fatal("managed secret still exists after delete")
	}
	if code := del("yours"); code != http.StatusNotFound {
		t.Fatalf("delete user-owned: %d, want 404", code)
	}
	if _, err := k.Typed.CoreV1().Secrets(notifNS).Get(context.Background(), "gameplane-notify-yours", metav1.GetOptions{}); err != nil {
		t.Fatal("user-owned secret was deleted")
	}
	if code := del("ghost"); code != http.StatusNotFound {
		t.Fatalf("delete missing: %d, want 404", code)
	}
}

func TestSinkSecretRequiresExclusiveManagedReference(t *testing.T) {
	const sink = "alerts"
	const name = sinkSecretPrefix + sink
	const managed = `{"name":"alerts","kind":"webhook","configRef":"gameplane-notify-alerts"}`
	const alias = `{"name":"other","kind":"webhook","configRef":"gameplane-notify-alerts"}`
	for _, tc := range []struct {
		label, sinks, manager string
	}{
		{"gitops", managed, ""},
		{"foreign", managed, "gitops"},
		{"alias", alias, managedByValue},
		{"shared", managed + "," + alias, managedByValue},
	} {
		t.Run(tc.label, func(t *testing.T) {
			store := newTestStore(t)
			seedNotifSinks(t, store, `{"sinks":[`+tc.sinks+`]}`)
			secret := notifSinkSecret(name, "https://existing.example")
			if tc.manager != "" {
				secret.Labels[ManagedByLabel] = tc.manager
			}
			client, k := smtClient(secret)
			r := notificationAdminRouter(t, store, k)
			rec := putSinkSecret(t, r, sink, map[string]string{"kind": "webhook", "url": "https://new.example"})
			if rec.Code != http.StatusConflict {
				t.Fatalf("accepted change, status %d: %s", rec.Code, rec.Body)
			}
			req := httptest.NewRequestWithContext(settingsAdminContext(t.Context()), http.MethodDelete, "/admin/notifications/sinks/alerts/secret", nil)
			rec = httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict && rec.Code != http.StatusNotFound {
				t.Fatalf("accepted cleanup, status %d: %s", rec.Code, rec.Body)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "update" || action.GetVerb() == "delete" {
					t.Fatalf("modified an external or shared Secret: %s", action.GetVerb())
				}
			}
		})
	}
}

func TestSinkSecretDoesNotReplaceOrRedirectHiddenSMTPPassword(t *testing.T) {
	store := newTestStore(t)
	seedNotifSinks(t, store, `{"sinks":[{"name":"mail","kind":"smtp","configRef":"gameplane-notify-mail"}]}`)
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gameplane-notify-mail", Namespace: notifNS, UID: "mail", ResourceVersion: "1",
			Labels: map[string]string{notify.SinkSecretLabel: "true", ManagedByLabel: managedByValue},
		},
		Data: map[string][]byte{
			"host": []byte("mail.example"), "from": []byte("sender@example.org"), "to": []byte("ops@example.org"),
			"username": []byte("mailer"), "password": []byte("hidden-password"),
		},
	}
	_, k := smtClient(secret)
	r := notificationAdminRouter(t, store, k)
	data := map[string]string{"kind": "smtp", "host": "mail.example", "from": "sender@example.org", "to": "ops@example.org", "username": "mailer"}
	save := func(want int, password string) {
		t.Helper()
		rec := putSinkSecret(t, r, "mail", data)
		if rec.Code != want || strings.Contains(rec.Body.String(), password) {
			t.Fatalf("password update status %d, expected %d without secret values", rec.Code, want)
		}
		got, err := k.Secrets(notifNS).Get(t.Context(), secret.Name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		value, ok := got.StringData["password"]
		if !ok {
			value = string(got.Data["password"])
		}
		if value != password {
			t.Fatal("unexpected stored SMTP password")
		}
	}
	save(http.StatusOK, "hidden-password")
	data["password"] = ""
	save(http.StatusOK, "hidden-password")
	// Explicit defaults do not change the endpoint used by notify.SendEmail.
	data["port"], data["tls"] = "587", "starttls"
	save(http.StatusOK, "hidden-password")
	for key, replacement := range map[string]string{"host": "other.example", "port": "25", "tls": "none", "username": "other", "to": "other@example.org"} {
		old := data[key]
		data[key] = replacement
		save(http.StatusConflict, "hidden-password")
		data[key] = old
	}
	data["password"] = configRedactedMarker
	save(http.StatusUnprocessableEntity, "hidden-password")
	data["password"], data["host"] = "new-password", "changed.example"
	save(http.StatusOK, "new-password")
}

func TestSinkSecretRechecksReferenceAfterSecretLookup(t *testing.T) {
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		t.Run(method, func(t *testing.T) {
			store := newTestStore(t)
			seedNotifSinks(t, store, `{"sinks":[{"name":"alerts","kind":"webhook","configRef":"gameplane-notify-alerts"}]}`)
			secret := notifSinkSecret("gameplane-notify-alerts", "https://existing.example")
			secret.Labels[ManagedByLabel] = managedByValue
			client, k := smtClient(secret)
			client.PrependReactor("get", "secrets", func(ktesting.Action) (bool, runtime.Object, error) {
				seedNotifSinks(t, store, `{"sinks":[{"name":"alerts","kind":"webhook","configRef":"external"}]}`)
				return false, nil, nil
			})
			r := notificationAdminRouter(t, store, k)
			body := strings.NewReader(`{"kind":"webhook","url":"https://new.example"}`)
			req := httptest.NewRequestWithContext(settingsAdminContext(t.Context()), method, "/admin/notifications/sinks/alerts/secret", body)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusConflict {
				t.Fatalf("sink changed while loading credential, status %d", rec.Code)
			}
			for _, action := range client.Actions() {
				if action.GetVerb() == "update" || action.GetVerb() == "delete" {
					t.Fatalf("used a stale credential reference for %s", action.GetVerb())
				}
			}
		})
	}
}
