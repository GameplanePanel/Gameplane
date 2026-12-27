package handlers

import (
	"net/http"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/GameplanePanel/gameplane/api/internal/auth"
	"github.com/GameplanePanel/gameplane/api/internal/kube"
	"github.com/GameplanePanel/gameplane/api/internal/notify"
)

func TestProviderReaderRejectsMissingStoreAndProjectsTheBinding(t *testing.T) {
	const name = "gameplane-auth-corp"
	if data, err := auth.NewK8sSecretReader(&kube.Client{}, notifNS)(t.Context(), name); err == nil || len(data) != 0 {
		t.Fatal("read provider from unavailable vault")
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: notifNS, UID: "external", ResourceVersion: "1",
			Labels:          map[string]string{auth.ProviderSecretLabel: "true"},
			OwnerReferences: []metav1.OwnerReference{{Kind: "ExternalSecret"}},
		},
		Data: map[string][]byte{"clientSecret": []byte("sensitive"), auth.ProviderRecipientKey: []byte(""), "other": []byte("private")},
	}
	r, k := providerSecretRouter(t, secret)
	data, err := auth.NewK8sSecretReader(k, notifNS)(t.Context(), name)
	_, present := data[auth.ProviderRecipientKey]
	if err != nil || !present || string(data["clientSecret"]) != "sensitive" || len(data) != 2 {
		t.Fatalf("external credential projection lost recipient evidence or returned unrelated keys: %v", err)
	}
	if got := putProviderSecret(t, r, "corp", map[string]string{"kind": "oidc", "issuer": "https://corp.example", "clientID": "corp-id", "clientSecret": "updated"}); got.Code != http.StatusConflict {
		t.Fatalf("adopted externally managed provider: %d", got.Code)
	}
}

func TestConflictingCredentialRejectsReadsEditsAndCleanup(t *testing.T) {
	for _, tc := range []struct{ section, key, path, body, settings, empty string }{
		{"auth", "corp", "/admin/auth/providers/corp/secret", secretCorp, authWithProvider(authCorp), localOnly},
		{"notifications", "ops", "/admin/notifications/sinks/ops/secret", opsWebhookBody,
			`{"sinks":[{"name":"ops","kind":"webhook","configRef":"gameplane-notify-ops"}]}`, `{"sinks":[]}`},
	} {
		t.Run(tc.section, func(t *testing.T) {
			f := newCredentialFixture(t)
			ctx := t.Context()
			name := credentialName(tc.section, tc.key)
			f.request(t, "PUT", tc.path, tc.body, nil, 200)
			vault := f.home.Secrets(credentialTestNS)
			s, err := vault.Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			s.Labels[auth.ProviderSecretLabel] = "true"
			s.Labels[notify.SinkSecretLabel] = "true"
			bad, err := vault.Update(ctx, s, metav1.UpdateOptions{})
			if err != nil {
				t.Fatal(err)
			}
			config := "/admin/config/" + tc.section
			if tc.section == "auth" {
				if values, err := auth.NewK8sSecretReader(f.home, credentialTestNS)(ctx, name); err == nil || len(values) != 0 {
					t.Fatal("provider read a conflicting credential")
				}
				f.request(t, "PUT", config, tc.settings, nil, http.StatusConflict)
			}
			if err := f.store.SetConfigValue(ctx, tc.section, tc.settings); err != nil {
				t.Fatal(err)
			}
			f.request(t, "PUT", tc.path, tc.body, nil, http.StatusConflict)
			f.request(t, "DELETE", tc.path, "", nil, http.StatusConflict)
			got := f.request(t, "PUT", config, tc.empty, nil, http.StatusOK)
			if strings.Contains(got.Body.String(), "cleanupVersions") {
				t.Fatal("issued cleanup token for conflicting credential")
			}
			now, err := vault.Get(ctx, name, metav1.GetOptions{})
			if err != nil || now.ResourceVersion != bad.ResourceVersion || now.UID != bad.UID {
				t.Fatalf("modified conflicting credential: %v", err)
			}
		})
	}
}

func TestReservedCredentialNamesAreRejectedBeforeCreation(t *testing.T) {
	f := newCredentialFixture(t)
	for _, tc := range []struct{ name, path, body string }{
		{"gameplane-auth-corp", "/admin/auth/providers/corp/secret", secretCorp},
		{"gameplane-notify-ops", "/admin/notifications/sinks/ops/secret", opsWebhookBody},
	} {
		t.Setenv("GAMEPLANE_SFTP_HOST_KEY_SECRET", tc.name)
		f.request(t, "PUT", tc.path, tc.body, nil, http.StatusConflict)
	}
	list, err := f.home.Secrets(credentialTestNS).List(t.Context(), metav1.ListOptions{})
	if err != nil || len(list.Items) > 0 {
		t.Fatalf("reserved credential created: %v", err)
	}
}
