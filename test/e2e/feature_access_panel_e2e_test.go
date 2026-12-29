//go:build e2e

package e2e

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
)

const featureAccessGames = "gameplane-games"

// Every mutation needs the session's CSRF token in X-Gameplane-CSRF.
func TestFeatureAccess_CSRF(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureAccessName("fa-csrf")
	role := map[string]any{"name": name, "description": "csrf", "permissions": []string{"servers:read"}}
	encoded, err := json.Marshal(role)
	if err != nil {
		t.Fatal(err)
	}
	wrong := *admin
	wrong.CSRF = "not-the-token"
	exists := func() bool {
		return strings.Contains(string(checkedWorkloadRequest(t, admin, http.MethodGet, "/roles", nil, http.StatusOK)), `"`+name+`"`)
	}

	t.Run("create_without_or_with_wrong_token_is_refused", func(t *testing.T) {
		resp, raw := featureAccessSend(t, admin.HTTP, http.MethodPost, admin.BaseURL+"/roles", string(encoded),
			map[string]string{"Content-Type": "application/json"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("POST without CSRF header: %d %s", resp.StatusCode, raw)
		}
		checkedWorkloadRequest(t, &wrong, http.MethodPost, "/roles", role, http.StatusForbidden)
		if exists() {
			t.Fatal("a refused request still created the role")
		}
	})
	featureAccessDelete(t, admin, "/roles/"+name)
	checkedWorkloadRequest(t, admin, http.MethodPost, "/roles", role, http.StatusCreated)

	t.Run("delete_with_wrong_token_is_refused", func(t *testing.T) {
		checkedWorkloadRequest(t, &wrong, http.MethodDelete, "/roles/"+name, nil, http.StatusForbidden)
		if !exists() {
			t.Fatal("a refused DELETE removed the role")
		}
		checkedWorkloadRequest(t, admin, http.MethodDelete, "/roles/"+name, nil, http.StatusNoContent)
	})
}

func TestFeatureAccess_AuditTrail(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	name := featureAccessName("fa-audit")
	path := "/roles/" + name
	since := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)

	featureAccessDelete(t, admin, path)
	checkedWorkloadRequest(t, admin, http.MethodPost, "/roles",
		map[string]any{"name": name, "permissions": []string{"servers:read"}}, http.StatusCreated)
	checkedWorkloadRequest(t, admin, http.MethodDelete, path, nil, http.StatusNoContent)
	missing := path + "-missing"
	checkedWorkloadRequest(t, admin, http.MethodDelete, missing, nil, http.StatusNotFound)
	deleted := featureAccessWaitAudit(t, admin, "DELETE "+missing, func(e featureAccessEvent) bool { return e.Path == missing })

	t.Run("records_actor_method_path_status_and_ip", func(t *testing.T) {
		got := featureAccessWaitAudit(t, admin, "DELETE "+path, func(e featureAccessEvent) bool {
			return e.Path == path && e.Method == http.MethodDelete
		})
		if got.Actor != adminUsername || got.Status != http.StatusNoContent || got.IP == "" || got.TS == "" {
			t.Fatalf("audit event of the delete: %+v", got)
		}
	})

	t.Run("pages_backwards_with_limit_and_before", func(t *testing.T) {
		before := "&before=" + strconv.FormatInt(deleted.ID+1, 10)
		all := featureAccessAudit(t, admin, "?limit=4"+before)
		first := featureAccessAudit(t, admin, "?limit=2"+before)
		if len(all) != 4 || len(first) != 2 || first[0].ID != deleted.ID || first[1].ID >= first[0].ID {
			t.Fatalf("first page: %+v of %+v", first, all)
		}
		second := featureAccessAudit(t, admin, "?limit=2&before="+strconv.FormatInt(first[1].ID, 10))
		if got := append(first, second...); !slices.Equal(got, all) {
			t.Fatalf("two pages of 2 = %+v, one page of 4 = %+v", got, all)
		}
	})

	export := func(t *testing.T, query url.Values) (*http.Response, []byte) {
		t.Helper()
		resp, raw, err := admin.Get("/admin/audit/export?" + query.Encode())
		if err != nil {
			t.Fatalf("export: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("export %v: HTTP %d %s", query, resp.StatusCode, raw)
		}
		return resp, raw
	}
	paths := func(t *testing.T, query url.Values) []string {
		t.Helper()
		query.Set("format", "json")
		_, raw := export(t, query)
		var events []featureAccessEvent
		if err := json.Unmarshal(raw, &events); err != nil {
			t.Fatalf("decode JSON export: %v", err)
		}
		var out []string
		for _, e := range events {
			if strings.HasPrefix(e.Path, path) {
				out = append(out, e.Method+" "+e.Path)
			}
		}
		return out
	}

	t.Run("exports_csv_and_json_downloads", func(t *testing.T) {
		resp, raw := export(t, url.Values{"format": {"csv"}, "since": {since}})
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/csv") {
			t.Fatalf("CSV content type %q", ct)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="gameplane-audit-`) || !strings.HasSuffix(cd, `.csv"`) {
			t.Fatalf("CSV disposition %q", cd)
		}
		rows, err := csv.NewReader(strings.NewReader(string(raw))).ReadAll()
		if err != nil {
			t.Fatalf("parse CSV: %v", err)
		}
		if want := "id,ts,actor,method,path,target,status,ip,reason"; strings.Join(rows[0], ",") != want {
			t.Fatalf("CSV header %v", rows[0])
		}
		if !slices.ContainsFunc(rows, func(r []string) bool {
			return r[2] == adminUsername && r[3] == http.MethodDelete && r[4] == path && r[6] == "204"
		}) {
			t.Fatalf("CSV export lacks the delete of %s", path)
		}
		resp, _ = export(t, url.Values{"format": {"json"}, "since": {since}})
		if cd := resp.Header.Get("Content-Disposition"); !strings.HasSuffix(cd, `.json"`) {
			t.Fatalf("JSON disposition %q", cd)
		}
	})

	t.Run("export_filters", func(t *testing.T) {
		both := []string{"DELETE " + path, "DELETE " + missing}
		cases := []struct {
			name  string
			query url.Values
			want  []string
		}{
			{"actor and method", url.Values{"actor": {adminUsername}, "method": {"DELETE"}, "since": {since}}, both},
			{"other actor", url.Values{"actor": {name}}, nil},
			{"other method", url.Values{"method": {"PUT"}, "since": {since}}, nil},
			{"status class", url.Values{"status": {"4xx"}, "since": {since}}, []string{"DELETE " + missing}},
			{"until before", url.Values{"until": {since}}, nil},
			{"since after", url.Values{"since": {time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}}, nil},
		}
		for _, c := range cases {
			if got := paths(t, c.query); !slices.Equal(got, c.want) {
				t.Errorf("%s: got %v, want %v", c.name, got, c.want)
			}
		}
		for _, bad := range []string{"format=xml", "status=abc", "since=yesterday"} {
			checkedWorkloadRequest(t, admin, http.MethodGet, "/admin/audit/export?"+bad, nil, http.StatusBadRequest)
		}
	})

	t.Run("verify_accepts_the_untouched_chain", func(t *testing.T) {
		raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/admin/audit/verify", nil, http.StatusOK)
		var v struct {
			OK      bool `json:"ok"`
			Checked int  `json:"checked"`
		}
		if err := json.Unmarshal(raw, &v); err != nil || !v.OK || v.Checked < 3 {
			t.Fatalf("verify: %s (%v)", raw, err)
		}
	})
}

// The port-forward peer is loopback, which the default trusted proxy list
// includes, so X-Forwarded-For names the client.
func TestFeatureAccess_TrustedProxy(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	anon := featureAnonymous(t)
	marker := featureAccessName("fa-xff")
	addrA := fmt.Sprintf("203.0.113.%d", rand.IntN(250)+1)
	addrB := fmt.Sprintf("198.51.100.%d", rand.IntN(250)+1)

	t.Run("forwarded_address_is_audited", func(t *testing.T) {
		featureAccessSend(t, anon.HTTP, http.MethodPost, anon.BaseURL+"/auth/logout?name="+marker, "",
			map[string]string{"X-Forwarded-For": addrA})
		got := featureAccessWaitAudit(t, admin, "logout "+marker, func(e featureAccessEvent) bool { return e.Target == marker })
		if got.IP != addrA {
			t.Fatalf("audit ip %q, want the forwarded %q", got.IP, addrA)
		}
	})

	t.Run("login_limit_is_per_forwarded_address", func(t *testing.T) {
		login := func(addr string) int {
			body := fmt.Sprintf(`{"username":%q,"password":"wrong-password-123456"}`, featureAccessName("nobody"))
			resp, _ := featureAccessSend(t, anon.HTTP, http.MethodPost, anon.BaseURL+"/auth/login", body,
				map[string]string{"Content-Type": "application/json", "X-Forwarded-For": addr})
			return resp.StatusCode
		}
		limited := false
		for range 40 {
			if limited = login(addrB) == http.StatusTooManyRequests; limited {
				break
			}
		}
		if !limited {
			t.Fatal("40 logins from one address were never limited")
		}
		if code := login("192.0.2." + strconv.Itoa(rand.IntN(250)+1)); code != http.StatusUnauthorized {
			t.Fatalf("login from another address: %d, want 401", code)
		}
	})
}

func TestFeatureAccess_PasswordRedaction(t *testing.T) {
	t.Parallel()
	const marker = "__gameplane_redacted__"
	const secret = "fa-join-password-81726354"
	admin := featureAdmin(t)
	tmplName := featureAccessName("fa-redact-tmpl")
	tmpl := newBusyboxTemplate(tmplName)
	if err := unstructured.SetNestedSlice(tmpl.Object, []any{
		map[string]any{"name": "joinPassword", "type": "password"},
		map[string]any{"name": "motd", "type": "string"},
	}, "spec", "configSchema"); err != nil {
		t.Fatal(err)
	}
	templates := envInstance.Dyn.Resource(gameTemplateGVR)
	created, err := templates.Create(t.Context(), tmpl, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create template: %v", err)
	}
	cleanupCreatedCR(t.Context(), t, templates, tmplName, created.GetUID())

	servers := envInstance.Dyn.Resource(gameServerGVR).Namespace(featureAccessGames)
	create := func(name, template string) types.UID {
		gs := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "gameplane.local/v1alpha1",
			"kind":       "GameServer",
			"metadata":   map[string]any{"name": name, "namespace": featureAccessGames},
			"spec": map[string]any{
				"templateRef": map[string]any{"name": template},
				"config":      map[string]any{"joinPassword": secret, "motd": "hello"},
			},
		}}
		obj, err := servers.Create(t.Context(), gs, metav1.CreateOptions{})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		cleanupCreatedCR(t.Context(), t, servers, name, obj.GetUID())
		return obj.GetUID()
	}
	read := func(t *testing.T, name string) (map[string]any, *unstructured.Unstructured) {
		t.Helper()
		raw := checkedWorkloadRequest(t, admin, http.MethodGet, "/servers/"+name+"?namespace="+featureAccessGames, nil, http.StatusOK)
		if strings.Contains(string(raw), secret) {
			t.Fatalf("GET /servers/%s returns the password", name)
		}
		obj := &unstructured.Unstructured{}
		if err := obj.UnmarshalJSON(raw); err != nil {
			t.Fatalf("decode server: %v", err)
		}
		config, _, _ := unstructured.NestedMap(obj.Object, "spec", "config")
		return config, obj
	}
	name := featureAccessName("fa-redact")
	uid := create(name, tmplName)
	waitForAccessTemplate(t, featureAccessGames, name, tmplName, uid)

	t.Run("password_values_are_returned_as_the_marker", func(t *testing.T) {
		config, _ := read(t, name)
		if config["joinPassword"] != marker || config["motd"] != "hello" {
			t.Fatalf("config %v", config)
		}
		list := checkedWorkloadRequest(t, admin, http.MethodGet, "/servers?namespace="+featureAccessGames, nil, http.StatusOK)
		if strings.Contains(string(list), secret) {
			t.Fatal("GET /servers returns a password")
		}
	})

	t.Run("saving_the_marker_keeps_the_stored_password", func(t *testing.T) {
		envInstance.Eventually(t, time.Minute, func() (bool, string) {
			_, obj := read(t, name)
			if err := unstructured.SetNestedField(obj.Object, "changed", "spec", "config", "motd"); err != nil {
				t.Fatal(err)
			}
			resp, raw, err := admin.Do(http.MethodPut, "/servers/"+name+"?namespace="+featureAccessGames, obj.Object)
			if err != nil {
				return false, err.Error()
			}
			_ = resp.Body.Close()
			return resp.StatusCode == http.StatusOK, fmt.Sprintf("PUT: %d %s", resp.StatusCode, raw)
		})
		live, err := servers.Get(t.Context(), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		config, _, _ := unstructured.NestedStringMap(live.Object, "spec", "config")
		if config["joinPassword"] != secret || config["motd"] != "changed" {
			t.Fatalf("stored config after saving the marker: %v", config)
		}
	})

	t.Run("unreadable_template_redacts_every_value", func(t *testing.T) {
		orphan := featureAccessName("fa-redact-orphan")
		create(orphan, "fa-no-such-template")
		config, _ := read(t, orphan)
		if config["joinPassword"] != marker || config["motd"] != marker {
			t.Fatalf("config of a server without a template: %v", config)
		}
	})
}

// A Secret the panel did not create, at the name the panel would use, is
// neither overwritten nor deleted.
func TestFeatureAccess_UnlabelledSecrets(t *testing.T) {
	t.Parallel()
	admin := featureAdmin(t)
	dep, err := envInstance.K8s.AppsV1().Deployments(featureAccessSystemNS).Get(t.Context(), "gameplane-api", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get the API deployment: %v", err)
	}
	ns := ""
	for _, env := range dep.Spec.Template.Spec.Containers[0].Env {
		if env.Name == "GAMEPLANE_CREDENTIALS_NAMESPACE" {
			ns = env.Value
		}
	}
	if ns == "" {
		t.Fatal("the API deployment names no credentials namespace")
	}
	secrets := envInstance.K8s.CoreV1().Secrets(ns)

	cases := []struct {
		name, prefix, route string
		body                map[string]any
	}{
		{"auth_provider_secret", "gameplane-auth-", "/admin/auth/providers/", map[string]any{
			"clientSecret": "fa-client-secret", "kind": "oidc", "issuer": "https://idp.example.invalid", "clientID": "fa",
		}},
		{"notification_sink_secret", "gameplane-notify-", "/admin/notifications/sinks/", map[string]any{
			"kind": "webhook", "url": "https://hooks.example.invalid/fa",
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			foreign, managed := featureAccessName("fa-foreign"), featureAccessName("fa-own")
			obj, err := secrets.Create(t.Context(), &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: c.prefix + foreign},
				Data:       map[string][]byte{"keep": []byte("original")},
			}, metav1.CreateOptions{})
			if err != nil {
				t.Fatalf("create the unlabelled Secret: %v", err)
			}
			t.Cleanup(func() {
				if err := secrets.Delete(context.WithoutCancel(t.Context()), obj.Name, metav1.DeleteOptions{}); err != nil {
					t.Errorf("delete the unlabelled Secret: %v", err)
				}
			})

			checkedWorkloadRequest(t, admin, http.MethodPut, c.route+foreign+"/secret", c.body, http.StatusConflict)
			resp, raw, err := admin.Delete(c.route + foreign + "/secret")
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode < 400 {
				t.Fatalf("DELETE of an unlabelled Secret: %d %s", resp.StatusCode, raw)
			}
			live, err := secrets.Get(t.Context(), obj.Name, metav1.GetOptions{})
			if err != nil || live.ResourceVersion != obj.ResourceVersion {
				t.Fatalf("unlabelled Secret changed or removed: %v", err)
			}

			featureAccessDelete(t, admin, c.route+managed+"/secret")
			checkedWorkloadRequest(t, admin, http.MethodPut, c.route+managed+"/secret", c.body, http.StatusOK)
			checkedWorkloadRequest(t, admin, http.MethodDelete, c.route+managed+"/secret", nil, http.StatusNoContent)
		})
	}
}
