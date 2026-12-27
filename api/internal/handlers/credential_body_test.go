package handlers

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The standalone store versions every update. Check the whole record, including
// its recipient binding, sharing annotation and version, after rejected requests.
func TestManagedCredentialRequiresOneUnambiguousBody(t *testing.T) {
	f := newCredentialFixture(t)
	const registrySecret = "/admin/registries/curseforge/secret"
	const webhook = `{"kind":"webhook","url":"https://hooks.example/sensitive","authorization":"Bearer sensitive"}`
	const smtp = `{"kind":"smtp","host":"mail.example","from":"sender@example.com","to":"ops@example.com","password":"sensitive"}`
	const ntfy = `{"kind":"ntfy","url":"https://notify.example/ops","token":"sensitive"}`
	const key = `{"apiKey":"sensitive"}`
	const share = `{"share":true}`
	for _, tc := range []struct {
		name, path, section, id, valid string
		limit                          int
		malformed, invalid             []string
	}{
		{"provider", "/admin/auth/providers/corp/secret", "auth", "corp", secretCorp, 1 << 20,
			[]string{
				`{"clientSecret":null}`,
				`{"clientSecret":"sensitive","kind":null}`,
				`{"clientSecret":"sensitive","issuer":null}`,
				`{"clientSecret":"sensitive","clientID":null}`,
				"{\"clientSecret\":\"\xff\"}",
				`{"clientSecret":"sensitive","ClientSecret":"second"}`,
				`{"clientSecret":"sensitive","client\u0053ecret":"second"}`,
				strings.Replace(secretCorp, `"issuer":`, `"issuer":"https://other.example","issuer":`, 1),
			}, []string{
				`{"clientSecret":"__gameplane_redacted__"}`,
				`{"clientSecret":"sensitive","kind":""}`,
				`{"clientSecret":"sensitive","issuer":""}`,
				`{"clientSecret":"sensitive","clientID":""}`,
				strings.Replace(secretCorp, "corp-id", "__gameplane_redacted__", 1),
			}},
		{"webhook", "/admin/notifications/sinks/ops/secret", "notifications", "ops", webhook, 1 << 20,
			[]string{
				`{"kind":"webhook","url":"https://hooks.example/new","authorization":null}`,
				`{"kind":"smtp","kind":"webhook","url":"https://hooks.example/new"}`,
				`{"kind":"webhook","url":"https://hooks.example/one","URL":"https://hooks.example/two"}`,
				`{"kind":"webhook","url":"https://hooks.example/new","authorization":"sensitive","authorization":""}`,
			}, []string{
				`{"kind":"webhook","url":"https://hooks.example/new","authorization":"__gameplane_redacted__"}`,
				`{"kind":"webhook","url":"https://hooks.example/new","authorization":"Bearer __gameplane_redacted__"}`,
				`{"kind":"webhook","url":"https://hooks.example/new","authorization":"Bearer\t__gameplane_redacted__"}`,
				`{"kind":"webhook","url":"https://hooks.example/new","token":"sensitive"}`,
				`{"kind":"slack","url":"https://hooks.example/new","password":"sensitive"}`,
			}},
		{"smtp", "/admin/notifications/sinks/mail/secret", "notifications", "mail", smtp, 1 << 20,
			[]string{
				strings.Replace(smtp, `"sensitive"`, "null", 1),
				strings.Replace(smtp, `"password":`, `"port":null,"password":`, 1),
				strings.Replace(smtp, `"password":`, `"Password":"old","password":`, 1),
			}, []string{
				strings.Replace(smtp, "sensitive", "__gameplane_redacted__", 1),
				strings.Replace(smtp, "sensitive", " __gameplane_redacted__ ", 1),
				strings.Replace(smtp, `"password":`, `"authorization":"new","password":`, 1),
			}},
		{"ntfy", "/admin/notifications/sinks/page/secret", "notifications", "page", ntfy, 1 << 20,
			[]string{
				strings.Replace(ntfy, `"sensitive"`, "null", 1),
				strings.Replace(ntfy, `"token":`, `"Token":"old","token":`, 1),
			}, []string{
				strings.Replace(ntfy, "sensitive", "__gameplane_redacted__", 1),
				strings.Replace(ntfy, `"token"`, `"authorization"`, 1),
			}},
		{"registry", registrySecret, "modRegistries", "curseforge", key, 1 << 20,
			[]string{
				`{"apiKey":null}`,
				`{"apiKey":"sensitive","apiKey":"second"}`,
				`{"apiKey":"sensitive","api\u212aey":"second"}`,
			}, []string{`{"apiKey":"__gameplane_redacted__"}`}},
		{"sharing", "/admin/registries/curseforge/share", "modRegistries", "curseforge", share, 1 << 10,
			[]string{`{"share":null}`, `{"share":true,"Share":false}`, `{"share":true,"share":false}`}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "sharing" {
				f.request(t, http.MethodPut, registrySecret, key, nil, 200)
			}
			atLimit := tc.valid + strings.Repeat(" ", tc.limit-len(tc.valid))
			f.request(t, http.MethodPut, tc.path, atLimit, nil, 200)
			get := func() *corev1.Secret {
				t.Helper()
				got, err := f.home.Secrets(credentialTestNS).Get(t.Context(), credentialName(tc.section, tc.id), metav1.GetOptions{})
				if err != nil || got == nil || got.ResourceVersion == "" {
					t.Fatalf("read versioned credential: %v", err)
				}
				return got
			}
			before := get()
			if tc.name == "sharing" && before.Annotations[curseforgeShareAnnotation] != "true" {
				t.Fatal("share was not enabled")
			}
			reject := func(body string, status int) {
				t.Helper()
				f.request(t, http.MethodPut, tc.path, body, nil, status)
				if !reflect.DeepEqual(before, get()) {
					t.Fatal("invalid request mutated the stored credential")
				}
			}
			for _, bad := range append(tc.malformed, "", "null", "[]", tc.valid+" {}", tc.valid+"!", atLimit+" ",
				strings.TrimSuffix(tc.valid, "}")+`,"unexpected":"sensitive"}`) {
				reject(bad, http.StatusBadRequest)
			}
			for _, invalid := range tc.invalid {
				reject(invalid, http.StatusUnprocessableEntity)
			}
		})
	}
}
