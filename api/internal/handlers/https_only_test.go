package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/GameplanePanel/gameplane/api/internal/kube"
)

// A dashboard OIDC provider must name an https issuer: the client secret is
// sent to its token endpoint. Loopback http is refused here too, outside the
// netguard test-binary exception's reach (no loopback literal is used).
func TestValidateAuthRefusesHTTPIssuer(t *testing.T) {
	for _, issuer := range []string{"http://idp.example", "http://keycloak.auth.svc.cluster.local:8080/realms/x", "idp.example"} {
		t.Run(issuer, func(t *testing.T) {
			body := `{"providers":[{"name":"local","kind":"local","enabled":true},` +
				`{"name":"corp","kind":"oidc","enabled":true,"issuer":"` + issuer + `","clientID":"g"}]}`
			_, err := validateAuth(false)([]byte(body))
			if err == nil || !strings.Contains(err.Error(), "providers[1].issuer must be an https URL") {
				t.Fatalf("validateAuth(%s) err = %v, want the https refusal", issuer, err)
			}
		})
	}
	body := `{"providers":[{"name":"local","kind":"local","enabled":true},` +
		`{"name":"corp","kind":"oidc","enabled":true,"issuer":"https://idp.example/realms/x","clientID":"g"}]}`
	if _, err := validateAuth(false)([]byte(body)); err != nil {
		t.Fatalf("https issuer refused: %v", err)
	}
}

// Notification sinks that carry a URL refuse plain http for every kind, and
// the error does not echo the URL.
func TestSinkSecretDataRefusesHTTPURL(t *testing.T) {
	for _, kind := range []string{"discord", "slack", "webhook", "ntfy"} {
		t.Run(kind, func(t *testing.T) {
			_, err := sinkSecretData(sinkSecretBody{Kind: kind, URL: "http://hooks.example/private-token", Authorization: "Bearer x"})
			if err == nil || err.Error() != "url must be an https URL" {
				t.Fatalf("http %s sink: err = %v, want the https refusal", kind, err)
			}
			if _, err := sinkSecretData(sinkSecretBody{Kind: kind, URL: "https://hooks.example/x"}); err != nil {
				t.Fatalf("https %s sink refused: %v", kind, err)
			}
		})
	}
}

// Cluster mode (not standalone) now refuses a kubeconfig whose server is plain
// http, like standalone mode already did, without echoing the server.
func TestMountClusters_CreateRefusesHTTPServer(t *testing.T) {
	reg := kube.NewRegistry("local")
	k := fakeKubeClientWithClusters()
	reg.Set("local", k)
	r := mountClustersRouter(t, k, reg)

	kubeconfig := `apiVersion: v1
kind: Config
clusters:
- cluster:
    server: http://remote-private.example.com:6443
  name: remote
contexts:
- context:
    cluster: remote
    user: admin
  name: remote
current-context: remote
users:
- name: admin
  user:
    token: fake-token`
	rr := doClusters(t, r, http.MethodPost, "/clusters/", map[string]any{"name": "remote", "kubeconfig": kubeconfig})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("http server accepted: %d %s", rr.Code, rr.Body)
	}
	if strings.Contains(rr.Body.String(), "remote-private.example.com") || strings.Contains(rr.Body.String(), "fake-token") {
		t.Fatalf("response echoes the kubeconfig: %s", rr.Body)
	}
}
